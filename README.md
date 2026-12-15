# pfly-cli

Edit your website on your computer, share a preview for feedback, and publish when you’re ready.

## Install

### Install script (macOS & Linux)

```sh
curl -fsSL https://raw.githubusercontent.com/reidransom/pfly-cli/main/install.sh | sh
```

Installs `pfly` into `~/.local/bin` (set `INSTALL_DIR=/path` or `VERSION=vX.Y.Z` to override). Running `pfly open` prepares `mise`, Git, and `git-credential-r2ware`. On [Linux arm64](docs/usage.md#git-on-linux-arm64), install Git from your distribution if it is missing. On other platforms pFly installs portable Git automatically when needed.

### Homebrew

```sh
brew install reidransom/tap/pfly
```

### mise

```sh
mise use -g github:reidransom/pfly-cli
```

### Go

```sh
go install github.com/reidransom/pfly-cli/cmd/pfly@latest
```

## Usage

See [docs/usage.md](docs/usage.md) for the full guide (`open`, `preview`, `share`, `sync`, `status`, `publish`, `doctor`, and `--json` usage for AI agents).

See [Install the pFly skill](docs/usage.md#install-the-pfly-skill) to use pFly with Claude Code or OpenCode.

## Development

```sh
mise run test
mise run lint
mise run build
```
