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
mise exec -- pfly --version
```

Mise’s minimum release age can delay updates. To install a specific release such as [v0.2.0](https://github.com/reidransom/pfly-cli/releases/tag/v0.2.0), run `mise use -g github:reidransom/pfly-cli@0.2.0`.

### Go

```sh
go install github.com/reidransom/pfly-cli/cmd/pfly@latest
```

## Usage

See [docs/usage.md](docs/usage.md) for the full guide (`open`, `preview`, `share`, `sync`, `status`, `publish`, `doctor`, and `--json` usage for AI agents).

[Install the pFly skill for Claude Code or OpenCode](docs/usage.md#install-the-pfly-skill) to manage your website in conversation.

## Development

```sh
mise run test
mise run lint
mise run build
```

### Documentation

[Install Jigyll](https://jigyll.r2ware.app/docs/installation/), then run these commands from the repository root to preview the docs locally.

```sh
cd docs
jigyll serve
```

Open <http://127.0.0.1:4000/>. To build the static site in `docs/_site/` without starting a server, run `jigyll build` from `docs/`.
