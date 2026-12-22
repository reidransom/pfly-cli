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

Mise’s minimum release age can delay updates. To install a specific release such as [v0.2.1](https://github.com/reidransom/pfly-cli/releases/tag/v0.2.1), run `mise use -g github:reidransom/pfly-cli@0.2.1`.

### Go

```sh
go install github.com/reidransom/pfly-cli/cmd/pfly@latest
```

## Usage

See [docs/usage.md](docs/usage.md) for the full guide (`open`, `preview`, `share`, `sync`, `status`, `publish`, `doctor`, and `--json` usage for AI agents).

If a Dash share or publication loses its final response, run
`pfly status --upload <uuid>` with the original upload ID. This reads that
attempt even after pFly restores your working branch. A Git push alone
doesn't establish that the website changed.

[Install the pFly skill for Claude Code or OpenCode](docs/usage.md#install-the-pfly-skill) to manage your website in conversation.

## Set up a website

For guided setup with an AI coding agent, copy the full
[pfly-setup directory](skills/pfly-setup/) (`SKILL.md` and `assets/`) into your
agent's skills directory (for example `~/.agents/skills/pfly-setup/`,
`~/.claude/skills/pfly-setup/`, `~/.codex/skills/pfly-setup/`, or
`${XDG_CONFIG_HOME:-~/.config}/opencode/skills/pfly-setup/`), then ask the
agent to use the `pfly-setup` skill in the website checkout. For Dash sites,
include the website's HTTPS Git URL.

Define `preview`, `local-status` and `remote-status` in the repository's
root `mise.toml`. Choose one [deployment contract](docs/usage.md#developer-setup).

- A generic provider supplies one `deploy` task and its own authentication.
- A Dash-managed site declares its exact HTTPS repository and supplies
  `deploy-prepare`, `deploy-build`, `deploy-upload` and `deploy-finalize`.
  The Git credential helper obtains short-lived hosting access. The build
  receives the prepared CDN URL without hosting credentials.

Review the project code before running it. Check each site with
`pfly doctor` and `pfly status` before its first release. See the
[Takeoff integration](docs/usage.md#takeoff-integration) for a managed example
and the [readiness checks](docs/usage.md#verify-before-enabling-a-site).

## Development

```sh
mise run test
mise run lint
mise run build
```

### Documentation

Run `mise run docs` and open <http://127.0.0.1:4000/>. Use
`mise run docs-build` to build the static site in `docs/_site/`.

Both tasks use Jigyll 1.19.0. The first build downloads the hosted pfly
theme specified in [docs/_config.yml](docs/_config.yml). To upgrade or roll
back, change `remote_theme` and restart the preview. Browsers load shared
assets from that release. Serve the generated search index and SVG sprite
alongside the HTML on the docs origin.
