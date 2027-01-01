// Package update checks GitHub releases for nilpntr/svtui and installs SHA256-verified binaries.
package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

const (
	Repo        = "nilpntr/svtui"
	maxDownload = 128 << 20
)

type Asset struct {
	Name        string `json:"name"`
	DownloadURL string `json:"browser_download_url"`
}

type Release struct {
	Version   string
	Binary    string // "svtui" or "kubectl-sveltos"
	Archive   Asset
	Checksums Asset
}

type Client struct {
	current string
	binary  string // "svtui" or "kubectl-sveltos"
	apiBase string
	token   string
	http    *http.Client
	goos    string
	goarch  string
	target  string // empty means os.Executable(); tests override this
}

// CurrentVersion resolves the running semantic version from ldflags or Go module build info.
func CurrentVersion(version string) string {
	bi, _ := debug.ReadBuildInfo()
	return versionFromBuildInfo(version, bi)
}

func versionFromBuildInfo(version string, bi *debug.BuildInfo) string {
	if v := canonical(version); semver.IsValid(v) {
		return v
	}
	if bi != nil && semver.IsValid(bi.Main.Version) {
		for _, setting := range bi.Settings {
			if setting.Key == "vcs.revision" {
				return version
			}
		}
		return bi.Main.Version
	}
	return version
}

func canonical(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if !strings.HasPrefix(v, "v") {
		return "v" + v
	}
	return v
}

// detectBinaryName returns "kubectl-sveltos" when invoked as the kubectl plugin, else "svtui".
func detectBinaryName(argv0 string) string {
	base := strings.TrimSuffix(filepath.Base(argv0), ".exe")
	if strings.HasPrefix(base, "kubectl-sveltos") {
		return "kubectl-sveltos"
	}
	return "svtui"
}

// New creates an update client for released builds. Dev, dirty, or snapshot builds return nil
// so local development binaries never overwrite themselves accidentally.
func New(version, argv0 string) *Client {
	current := CurrentVersion(version)
	if os.Getenv("SVTUI_NO_UPDATE_CHECK") != "" ||
		!semver.IsValid(current) ||
		strings.Contains(current, "dirty") ||
		strings.Contains(current, "SNAPSHOT") ||
		strings.Contains(current, "-dev") {
		return nil
	}
	token := os.Getenv("GITHUB_TOKEN")
	if token == "" {
		token = os.Getenv("GH_TOKEN")
	}
	return &Client{
		current: current,
		binary:  detectBinaryName(argv0),
		apiBase: "https://api.github.com",
		token:   token,
		http:    &http.Client{Timeout: 2 * time.Minute},
		goos:    runtime.GOOS,
		goarch:  runtime.GOARCH,
	}
}

func (c *Client) Current() string { return c.current }
func (c *Client) Binary() string  { return c.binary }

func (c *Client) doGet(ctx context.Context, url, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "svtui/"+c.current)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	return c.http.Do(req)
}

func (c *Client) Check(ctx context.Context) (*Release, error) {
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	url := strings.TrimRight(c.apiBase, "/") + "/repos/" + Repo + "/releases/latest"
	resp, err := c.doGet(checkCtx, url, "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github releases API returned %s", resp.Status)
	}

	var rel struct {
		Tag        string  `json:"tag_name"`
		Draft      bool    `json:"draft"`
		Prerelease bool    `json:"prerelease"`
		Assets     []Asset `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return nil, fmt.Errorf("decode release metadata: %w", err)
	}
	v := canonical(rel.Tag)
	if rel.Draft || rel.Prerelease || !semver.IsValid(v) || semver.Prerelease(v) != "" || semver.Compare(v, c.current) <= 0 {
		return nil, nil
	}

	wantArchive := fmt.Sprintf("%s_%s_%s_%s.%s", c.binary, strings.TrimPrefix(v, "v"), c.goos, c.goarch, archiveFormat(c.goos))
	out := &Release{Version: v, Binary: c.binary}
	for _, a := range rel.Assets {
		if a.DownloadURL == "" {
			continue
		}
		switch a.Name {
		case wantArchive:
			out.Archive = a
		case "checksums.txt":
			out.Checksums = a
		}
	}
	if out.Archive.DownloadURL == "" || out.Checksums.DownloadURL == "" {
		return nil, nil // release created before GoReleaser finished attaching assets
	}
	return out, nil
}

func archiveFormat(goos string) string {
	if goos == "windows" {
		return "zip"
	}
	return "tar.gz"
}

func (c *Client) download(ctx context.Context, a Asset, limit int64) ([]byte, error) {
	resp, err := c.doGet(ctx, a.DownloadURL, "application/octet-stream")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: %s", a.Name, resp.Status)
	}
	return readLimited(resp.Body, limit)
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("release asset exceeds %d bytes", limit)
	}
	return b, nil
}

// Install downloads the release archive and checksums.txt, verifies SHA256, extracts only
// the target executable, and atomically replaces the running binary on disk.
func (c *Client) Install(ctx context.Context, rel Release) (string, error) {
	checksums, err := c.download(ctx, rel.Checksums, 1<<20)
	if err != nil {
		return "", fmt.Errorf("download checksums: %w", err)
	}
	expected, err := archiveChecksum(checksums, rel.Archive.Name)
	if err != nil {
		return "", err
	}
	archive, err := c.download(ctx, rel.Archive, maxDownload)
	if err != nil {
		return "", fmt.Errorf("download update: %w", err)
	}
	if actual := sha256.Sum256(archive); !bytes.Equal(expected, actual[:]) {
		return "", errors.New("release archive checksum does not match checksums.txt")
	}

	binName := rel.Binary
	if binName == "" {
		binName = c.binary
	}
	binary, err := extractBinary(archive, c.goos, binName)
	if err != nil {
		return "", err
	}

	path := c.target
	if path == "" {
		path, err = os.Executable()
		if err != nil {
			return "", err
		}
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	if err := replaceBinary(path, binary, st.Mode().Perm()); err != nil {
		return "", fmt.Errorf("replace %s: %w", path, err)
	}
	return path, nil
}

func replaceBinary(targetPath string, content []byte, perm os.FileMode) error {
	dir := filepath.Dir(targetPath)
	tmp, err := os.CreateTemp(dir, ".svtui-update-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	if err := os.Rename(tmpPath, targetPath); err != nil {
		// Windows cannot rename over a running executable directly; move old aside first.
		oldPath := targetPath + ".old"
		_ = os.Remove(oldPath)
		if rerr := os.Rename(targetPath, oldPath); rerr != nil {
			return err
		}
		if rerr := os.Rename(tmpPath, targetPath); rerr != nil {
			_ = os.Rename(oldPath, targetPath)
			return rerr
		}
		_ = os.Remove(oldPath)
	}
	cleanup = false
	return nil
}

func archiveChecksum(checksums []byte, name string) ([]byte, error) {
	for _, line := range strings.Split(string(checksums), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
			sum, err := hex.DecodeString(fields[0])
			if err != nil || len(sum) != sha256.Size {
				return nil, fmt.Errorf("invalid checksum for %s", name)
			}
			return sum, nil
		}
	}
	return nil, fmt.Errorf("no checksum for %s", name)
}

func extractBinary(archive []byte, goos, binName string) ([]byte, error) {
	want := binName
	if goos == "windows" {
		want += ".exe"
		z, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		if err != nil {
			return nil, err
		}
		for _, f := range z.File {
			if f.Name == want && f.Mode().IsRegular() {
				r, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer r.Close()
				return executableBytes(r)
			}
		}
	} else {
		gz, err := gzip.NewReader(bytes.NewReader(archive))
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for {
			h, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, err
			}
			if h.Name == want && h.Typeflag == tar.TypeReg {
				return executableBytes(tr)
			}
		}
	}
	return nil, fmt.Errorf("release archive has no %s executable", want)
}

func executableBytes(r io.Reader) ([]byte, error) {
	b, err := readLimited(r, maxDownload)
	if err == nil && len(b) == 0 {
		err = errors.New("release executable is empty")
	}
	return b, err
}
