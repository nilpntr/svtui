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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeTarGz(t *testing.T, name string, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{
		Name:     name,
		Mode:     0o755,
		Size:     int64(len(data)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeZip(t *testing.T, name string, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCheckAndInstall_SvtuiAndKubectlPlugin(t *testing.T) {
	for _, tc := range []struct {
		name   string
		binary string
		goos   string
		goarch string
		ext    string
	}{
		{name: "svtui darwin arm64", binary: "svtui", goos: "darwin", goarch: "arm64", ext: "tar.gz"},
		{name: "kubectl-sveltos linux amd64", binary: "kubectl-sveltos", goos: "linux", goarch: "amd64", ext: "tar.gz"},
		{name: "svtui windows amd64", binary: "svtui", goos: "windows", goarch: "amd64", ext: "zip"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newPayload := []byte("#!/bin/sh\necho updated-" + tc.binary + "-v0.2.0\n")
			archiveName := tc.binary + "_0.2.0_" + tc.goos + "_" + tc.goarch + "." + tc.ext
			var archive []byte
			if tc.ext == "zip" {
				archive = makeZip(t, tc.binary+".exe", newPayload)
			} else {
				archive = makeTarGz(t, tc.binary, newPayload)
			}
			sum := sha256.Sum256(archive)
			checksums := hex.EncodeToString(sum[:]) + "  " + archiveName + "\n"

			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/" + Repo + "/releases/latest":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"tag_name": "v0.2.0",
						"assets": []Asset{
							{Name: archiveName, DownloadURL: srv.URL + "/download/" + archiveName},
							{Name: "checksums.txt", DownloadURL: srv.URL + "/download/checksums.txt"},
						},
					})
				case "/download/" + archiveName:
					_, _ = w.Write(archive)
				case "/download/checksums.txt":
					_, _ = w.Write([]byte(checksums))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			target := filepath.Join(t.TempDir(), tc.binary)
			if err := os.WriteFile(target, []byte("old-binary"), 0o755); err != nil {
				t.Fatal(err)
			}

			c := &Client{
				current: "v0.1.0",
				binary:  tc.binary,
				apiBase: srv.URL,
				http:    srv.Client(),
				goos:    tc.goos,
				goarch:  tc.goarch,
				target:  target,
			}

			rel, err := c.Check(context.Background())
			if err != nil {
				t.Fatalf("Check failed: %v", err)
			}
			if rel == nil || rel.Version != "v0.2.0" || rel.Binary != tc.binary {
				t.Fatalf("unexpected release: %+v", rel)
			}

			installedPath, err := c.Install(context.Background(), *rel)
			if err != nil {
				t.Fatalf("Install failed: %v", err)
			}
			got, err := os.ReadFile(installedPath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, newPayload) {
				t.Fatalf("installed binary mismatch: got %q, want %q", got, newPayload)
			}
			st, err := os.Stat(installedPath)
			if err != nil {
				t.Fatal(err)
			}
			if st.Mode().Perm() != 0o755 {
				t.Fatalf("expected 0755 permissions preserved, got %o", st.Mode().Perm())
			}
		})
	}
}

func TestInstallRejectsChecksumMismatch(t *testing.T) {
	archiveName := "svtui_0.2.0_darwin_arm64.tar.gz"
	archive := makeTarGz(t, "svtui", []byte("tampered"))
	badChecksums := strings.Repeat("0", 64) + "  " + archiveName + "\n"

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/download/" + archiveName:
			_, _ = w.Write(archive)
		case "/download/checksums.txt":
			_, _ = w.Write([]byte(badChecksums))
		}
	}))
	defer srv.Close()

	target := filepath.Join(t.TempDir(), "svtui")
	if err := os.WriteFile(target, []byte("original"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := &Client{
		current: "v0.1.0",
		binary:  "svtui",
		apiBase: srv.URL,
		http:    srv.Client(),
		goos:    "darwin",
		goarch:  "arm64",
		target:  target,
	}
	_, err := c.Install(context.Background(), Release{
		Version:   "v0.2.0",
		Binary:    "svtui",
		Archive:   Asset{Name: archiveName, DownloadURL: srv.URL + "/download/" + archiveName},
		Checksums: Asset{Name: "checksums.txt", DownloadURL: srv.URL + "/download/checksums.txt"},
	})
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("expected checksum mismatch error, got %v", err)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "original" {
		t.Fatalf("target binary was modified on checksum failure: %q", got)
	}
}

func TestNewDisablesDevAndOptOut(t *testing.T) {
	if c := New("0.1.0-dev", "svtui"); c != nil {
		t.Fatalf("expected nil client for dev build, got %+v", c)
	}
	if c := New("v0.1.0-dirty", "svtui"); c != nil {
		t.Fatalf("expected nil client for dirty build, got %+v", c)
	}
	t.Setenv("SVTUI_NO_UPDATE_CHECK", "1")
	if c := New("v0.1.0", "svtui"); c != nil {
		t.Fatalf("expected nil client when SVTUI_NO_UPDATE_CHECK is set")
	}
}

func TestDetectBinaryName(t *testing.T) {
	if got := detectBinaryName("/opt/homebrew/bin/kubectl-sveltos"); got != "kubectl-sveltos" {
		t.Fatalf("got %q, want kubectl-sveltos", got)
	}
	if got := detectBinaryName("/usr/local/bin/svtui"); got != "svtui" {
		t.Fatalf("got %q, want svtui", got)
	}
}
