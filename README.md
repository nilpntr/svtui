# svtui

<p align="center">
  <img src="docs/images/banner.png" alt="svtui — Project Sveltos TUI with live diagnostics preview" width="100%" />
</p>

Terminal interface for [Project Sveltos](https://projectsveltos.github.io/sveltos/). Built in Go with Bubble Tea v2, Bubbles v2, and Lip Gloss v2, modeled on `tuig`'s screen-stack navigation and Sugiyama layered DAG architecture.

## Capabilities

- **Live Watch + Switchable Pull mode**: Uses `client-go` dynamic List+Watch streams with automatic reconnect and relist, plus instant switching to Pull mode (`m`, `:pull`, `:watch`, or `--mode pull`) with configurable polling interval (`:interval 5s`, `--interval`).
- **Master-level switching**: Fuzzy namespace picker (`N`, `:ns <name>`, `0` for all namespaces) with per-namespace resource and error counts, live kubeconfig context switching (`C`, `:ctx <name>`) without restarting, and managed cluster scoping (`c`, `:cluster <name>`).
- **Deep failure diagnostics**: Surfaces failed clusters, failed features, consecutive failure counts, Helm ownership conflicts, outdated Helm charts, configuration drift history, pending suspended changes, and missing `dependsOn` references right at the top of detail and preview views.
- **Interactive workflow DAGs**: Press `f` in Profile, ClusterSummary, or ClusterPromotion views, or open the fleet-wide **Topology** tab, for a Sugiyama layered DAG with transitive reduction, crossing minimization, animated active-edge sparks, `H`/`J`/`K`/`L` panning, and `enter` drill-down.
- **Vim keybindings and native text copy**: Full vim motions (`j`/`k`, counts like `5j`, `gg`/`G`, `ctrl+d`/`u`, `ctrl+f`/`b`, `H`/`M`/`L`, `/` search with `n`/`N`, `]`/`[` section jumping, `:` command line, `?` help overlay). Native terminal drag-to-select works out of the box (`v` or `--mouse` toggles clickable mouse mode), and `y` copies to both the OS clipboard and OSC 52.
- **Confirmed day-2 actions**: Force Redeploy (`r`), Pause or Resume (`P`), Approve Manual Promotion Stage (`a`), Raw YAML (`Y`), and self-update (`u` / `:update` with SHA256 verification). Pass `--read-only` to disable all write actions.

## Screenshots

### Profile Diagnostics & Addon Overview
<p align="center">
  <img src="docs/images/profile-detail.png" alt="ClusterProfile diagnostics, Helm charts, PolicyRefs, and ClusterSummaries" width="100%" />
</p>

### Interactive Workflow DAG & Fleet Topology
<p align="center">
  <img src="docs/images/dag.png" alt="ClusterProfile interactive workflow DAG" width="49%" />
  <img src="docs/images/topology.png" alt="Fleet Topology DAG across Profiles and Clusters" width="49%" />
</p>

### Managed Clusters & Multi-Stage Promotions
<p align="center">
  <img src="docs/images/clusters.png" alt="Managed Clusters list with Push and Pull mode badges" width="49%" />
  <img src="docs/images/promotions.png" alt="ClusterPromotion detail with per-stage rollout progress" width="49%" />
</p>

## Build and run

```bash
make build                       # builds and signs ./svtui and ./kubectl-sveltos
./svtui                          # live Watch mode against current kubeconfig context
./svtui --mode pull --interval 5s
./svtui --kubeconfig ~/.kube/config --context my-mgmt -n prod
./svtui --read-only
./svtui --mouse                  # enable mouse click/wheel capture on startup
./svtui --demo                   # interactive offline demo fleet
```

## Install as a kubectl plugin

Install `kubectl-sveltos` on your `PATH` to invoke it as `kubectl sveltos`:

```bash
make install-plugin                     # installs signed svtui and kubectl-sveltos to ~/.local/bin
make install-plugin INSTALL_DIR=/usr/local/bin
kubectl plugin list                     # confirms kubectl-sveltos is discovered
kubectl sveltos                         # launches in live Watch mode
kubectl sveltos -n prod --mode pull
kubectl sveltos --demo
```

A Krew plugin manifest template is also provided at `krew/sveltos.yaml` and published automatically by GoReleaser when `KREW_INDEX_OWNER` and `KREW_INDEX_REPO` are configured.

## Releases and binary signing

Releases are built with GoReleaser v2 (`.goreleaser.yaml`) and GitHub Actions (`.github/workflows/release.yml`) on `v*` tags:

- Builds static binaries for `svtui` and `kubectl-sveltos` across `darwin`, `linux`, and `windows` (`amd64`, `arm64`).
- Signs `checksums.txt`, every release archive, and every compiled binary with keyless Sigstore Cosign OIDC (`*.sigstore.json` bundles) when run in CI.
- Generates CycloneDX SBOMs via Syft and SHA256 `checksums.txt`.
- Signs and notarizes macOS binaries with Apple Developer ID when `MACOS_SIGN_P12` and `MACOS_NOTARY_*` secrets are set; local macOS builds are signed with `codesign` via `scripts/sign-binary.sh` (set `CODESIGN_IDENTITY` for Developer ID or default to ad-hoc signing).

Verify a released binary or archive with Cosign:

```bash
cosign verify-blob \
  --bundle kubectl-sveltos.sigstore.json \
  --certificate-identity-regexp "https://github.com/.*" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com" \
  kubectl-sveltos
```

## Keybindings

| Key | Action |
| --- | --- |
| `tab` / `gt`, `shift+tab` / `gT` | Next or previous tab (`2gt` jumps to tab 2) |
| `j` / `k`, `gg` / `G`, `5j` | Move down/up, top/bottom, numeric repeat |
| `ctrl+d` / `ctrl+u`, `ctrl+f` / `ctrl+b` | Scroll half page or full page |
| `H` / `M` / `L` | Top, middle, or bottom visible row (or pan DAG with `H`/`J`/`K`/`L`) |
| `/` and `n` / `N` | Fuzzy filter list or search detail view |
| `enter` / `l` | Open detail screen or drill into DAG node |
| `q` / `esc` | Back one screen or quit from home |
| `d` / `f` / `J` / `K` | Toggle split preview, focus preview, scroll preview |
| `f` (in detail views) | Toggle interactive workflow DAG |
| `Y` (in detail views) | Toggle syntax-colored Raw YAML view |
| `y` / `K` | Copy resource command/YAML/node to clipboard (OS + OSC 52) |
| `v` | Toggle mouse click capture vs native drag-to-select text mode |
| `]` / `[` (in detail views) | Jump to next or previous section |
| `m` | Toggle live Watch mode and Pull mode |
| `R` | Force immediate refresh |
| `N` / `0` | Open Namespace picker / switch to all namespaces |
| `C` | Open Kubeconfig Context picker |
| `c` | Open Managed Cluster filter picker |
| `e` | Toggle Errors-only filter |
| `r` | Force Redeploy (with confirmation) |
| `P` | Pause or Resume resource (with confirmation) |
| `a` | Approve manual ClusterPromotion stage (with confirmation) |
| `u` | Check for updates, or download, verify SHA256, and restart into a new release |
| `:` | Open vim command line (`:ns`, `:ctx`, `:watch`, `:pull`, `:interval`, `:mouse`, `:update`, `:q`, `:qa`) |
| `?` | Show keybinding reference |

## Testing

```bash
make test    # runs unit tests, UI harness tests, and real kube-apiserver + Sveltos CRD integration tests
make lint    # runs gofmt and go vet
```
