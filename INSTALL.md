# Installation dependencies

## Runtime dependencies

Install these separately; they are not bundled with TTYphoon:

| Dependency | Required for |
| --- | --- |
| [Git](https://git-scm.com/install/) (`git`) | Git integration |
| [tmux](https://github.com/tmux/tmux/wiki/Installing) (`tmux`) | Terminal multiplexing |
| [GitHub Copilot CLI](https://docs.github.com/en/copilot/how-tos/copilot-cli/set-up-copilot-cli/install-copilot-cli) (`copilot`) | The GitHub Copilot AI service |

Git and tmux should be installed for the corresponding TTYphoon features.
The Copilot CLI is needed only if you use the Copilot service; other AI
services do not require it. The CLI must be compatible with the Copilot Go SDK
used by TTYphoon. SDK v2.0.3 was verified with CLI v1.0.116.

TTYphoon looks for `copilot` on `PATH`. To use another installation, set
`COPILOT_CLI_PATH` to the executable path in the environment or in the
Copilot service's `Env` settings. Use an account with Copilot access; the
tested sign-in uses GitHub CLI. See the
[Copilot setup guide](docs/AI-Copilot.md) for details.

Linux releases also require GTK4, WebKitGTK 6.0, and X11 runtime libraries.

## Optional

- [GitHub CLI](https://cli.github.com/) (`gh`): sign in to GitHub for the
  Copilot service. If Copilot is not signed in, TTYphoon can open a terminal
  pane for `gh auth login` and retry the request after successful sign-in.
- [ripgrep](https://github.com/BurntSushi/ripgrep#installation) (`rg`):
  preferred for searching. TTYphoon falls back to `grep` when ripgrep is
  unavailable; search requires one of them.

## Building from source

Install the following build dependencies:

- Go 1.26 or later, as specified in [go.mod](go.mod).
- A C compiler and CGO; builds set `CGO_ENABLED=1`.
- [Wails v3](https://wails.io/), matching the version of
  `github.com/wailsapp/wails/v3` in [go.mod](go.mod). The build invokes it as
  `wails`; the Go-installed CLI is named `wails3`, so make it available as
  `wails` too.
- Node.js 20.19+ in the 20.x series, 22.12+ in the 22.x series, or 24+ (see
  [frontend/package.json](frontend/package.json)), with npm.
- GNU Make, for the `make build` target.
- Git, to obtain the source and Git-hosted frontend dependencies.

For example, from the repository root on macOS or Linux with the default Go
bin directory (`GOBIN` unset), install the matching Wails CLI and provide the
name used by the build:

```sh
go install github.com/wailsapp/wails/v3/cmd/wails3@"$(go list -m -f '{{.Version}}' github.com/wailsapp/wails/v3)"
ln -s "$(go env GOPATH)/bin/wails3" "$(go env GOPATH)/bin/wails"
```

Ensure that the Go bin directory is on `PATH`. If `wails` already exists,
check that it points to the matching CLI instead of replacing it blindly.

On macOS, install the Xcode command line tools for the native compiler and
SDK. On Linux, install `pkg-config` and the GTK4, WebKitGTK 6.0, and X11
development libraries. For example, the Ubuntu CI build installs
`build-essential pkg-config libgtk-4-dev libwebkitgtk-6.0-dev libx11-dev`.

Install the locked frontend dependencies with
`npm --prefix frontend ci --allow-git=root`, then run `make build` from the
repository root. See [build/README.md](build/README.md) for platform build
details.
