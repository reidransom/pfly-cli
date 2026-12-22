---
name: pfly-setup
description: Configure or migrate a website repository to the pFly CLI for local serving, shared previews and live deployment. Use for developer setup of mise tasks, Dash remotes and Takeoff builds, including Jigyll sites at the root or in docs/.
---

# Set up a website for pFly

Implement and test the integration in the requested checkout. Setup alone
does not authorize a push, a deployment or changes to hosting settings.

| Goal | Command | What happens |
| --- | --- | --- |
| Serve locally | `pfly preview` | Start or reuse Local Preview |
| Share a preview | `pfly share -m "Summary"` | Save all unignored edits, push the working branch and deploy a preview anyone with the link can see |
| Deploy live | `pfly publish` | Review the revision and live URL, then publish through `main` after approval |

## Locate the site

- Inspect the Git root, branch, edits, remotes, upstreams, mise tasks, site config, build scripts, ignore rules and deployment workflows before running project code. Preserve existing edits, unrelated tasks, compatible tool pins and the site's theme and base URL.
- Identify the site source and output. In pfly-cli, preserve `docs` and `docs-build`. The source is `docs/` and the output is `docs/_site/`. A standalone Jigyll site often builds from the repository root.
- Resolve the provider from the request or checkout. For Dash, use the canonical HTTPS website Git URL. Never derive it from the theme owner, forge name or public domain. If missing, ask the user for that URL; complete only local tasks and build checks until it is provided, and leave unresolved hosting settings out of the checkout.

## Wire up local serving

Merge `preview`, `local-status` and the needed tools from [assets/mise.toml](assets/mise.toml)
(in this skill directory alongside `SKILL.md`) into a regular **root** `mise.toml`. Each required task needs its own `run`
there. Omit `dir = "docs"` throughout for a root site. For nested sites,
set each task's `dir` to the site source. Reuse compatible server tooling.

- `preview` starts or reuses this checkout's server, waits for HTTP and returns its URL. Use `jigyll up --json`. Keep foreground `jigyll serve` in the existing developer task.
- `local-status` checks the same source, host and port without starting anything. Use `jigyll status --json`. A stopped server should succeed with `{"running":false}`.
- For every result task, emit one small JSON object on stdout. Send diagnostics to stderr and propagate failures. Never run one pFly workflow task from another.

## Choose one deployment contract

### Dash hosting

1. Merge the remaining [assets/mise.toml](assets/mise.toml) settings and tasks into the Git root and [assets/project.toml](assets/project.toml) (both in this skill directory) into `project.toml` **beside the site config**. Takeoff reads its current directory. Define all seven tasks together. Migrate any old `deploy` task out of that reserved name.
2. Replace `<site>` in both templates with the verified slug. Set `PFLY_REPOSITORY` in `[env]` to the literal `https://r2ware.dev/git/<site>.git` URL, preserving any Dash subdomain and non-default port. Match the service origin in Takeoff.
3. Keep `remote-status`, `deploy-prepare`, `deploy-upload` and `deploy-finalize` independent of other tasks. Preserve `--api-key-env PFLY_API_TOKEN`, `--expect-site` and the optional branch and upload selectors for status. The Git helper supplies scoped grants. Keep secrets, dotenv imports and other `PFLY_*` assignments out of the configuration.
4. Build once in `deploy-build` without credentials. Match the generated directory to Takeoff's `directory`. Use `PFLY_CDN_URL` for revisioned assets and route only `assets-rev/` to the CDN. Keep hosted pfly-theme URLs pinned and serve `assets/search-data.json` and `assets/file-tree-icons.svg` from the site origin. If nothing needs revisioning, omit CDNware and Facet, use `jigyll build -q >&2` and set `cdn_prefixes = []`.

### Generic provider

Keep the provider's own authentication and use `origin`. Implement
`remote-status` with actual `shared_preview` and `live_website` snapshots
(branch, URL, deployed flag and state). Use `null` for an absent preview.
Omit `PFLY_REPOSITORY` and the four managed phases. A single `deploy` task
checks `PFLY_REVISION`, `PFLY_BRANCH`, `PFLY_ENVIRONMENT` and, for live
releases, `PFLY_TARGET_URL` before deployment. Return `url`, `branch` and
`environment` on success.

## Install mise and the project tools

Include `"github:reidransom/pfly-cli"` in `[tools]` as in the template,
preserving any compatible pin. Review the finished root `mise.toml` before
trusting it. Run this POSIX shell snippet from the Git root on macOS or
Linux, even when the site lives in `docs/`. It uses the [official installer](https://mise.jdx.dev/installing-mise.html)
only when mise is missing.

```sh
set -e
if ! command -v mise >/dev/null 2>&1; then
  export PATH="$HOME/.local/bin:$PATH"
  if [ ! -x "$HOME/.local/bin/mise" ]; then
    installer="$(mktemp)"
    trap 'rm -f "$installer"' EXIT
    curl -fsSL https://mise.run -o "$installer"
    MISE_INSTALL_PATH="$HOME/.local/bin/mise" sh "$installer"
    rm -f "$installer"
    trap - EXIT
  fi
fi
mise --version
mise trust ./mise.toml
mise install
mise exec -- pfly --version
```

Many agent environments run each command in a fresh, non-interactive shell.
When `mise` is not on the default `PATH`, prepend `"$HOME/.local/bin"` to
`PATH` (or invoke `"$HOME/.local/bin/mise"`) in subsequent commands rather
than editing shell profiles or global tool settings. If network access or
installation is blocked by the environment or awaiting approval, report the
blocker and wait for the user. Resolve installation errors before running
site commands. If `pfly --version` is unavailable or incompatible, run
`mise exec -- pfly <args>` and document that invocation.

## Connect the Dash website remote

Skip this step for generic providers. A separate website remote requires
dual-remote support. The `latest` tool selector can resolve to an older
release such as 0.3.0, which only supports `origin`. Prefer a compatible
local build in that case and verify the selected remote with `pfly status --json`.

Check `git remote get-url --all <name>` and `git remote get-url --push --all <name>`.
Exactly one of `origin` and `pfly` must have one effective fetch URL and one
push URL, both matching `PFLY_REPOSITORY`. Reuse a match. If `origin` is a
forge, preserve it and its upstreams. When the name is free, use
`git remote add pfly <exact-website-git-url>`. Flag conflicts without
overwriting remotes.

Use `pfly login` if needed (`--no-browser` in headless sessions, and `--origin <url>`
for a non-default Dash host); relay any sign-in URL and wait for the user to
approve in their browser without asking for credentials in chat. Verify the
default fetch mapping and fetch the selected remote (for example,
`git fetch --no-tags pfly`) so status can compare revisions. For publication, the working branch must contain the
website remote's `main`. An existing local `main` must equal or be an
ancestor of that remote tip. Report missing or divergent history without
seeding, resetting or force-pushing.

Dash can create the standard `preview` destination on the first share.
Custom preview branches must already be enabled.

## Verify without publishing

1. Ignore generated output in Git. Extend Jigyll's `exclude` list to keep project config, scripts and unrelated files out of the published tree. Inspect the output itself. Git ignore rules alone do not filter the site.
2. For the managed template, run only the reviewed build in an isolated copy with `PFLY_CDN_URL=https://cdn.example.invalid/site/preview/assets-rev/ mise run deploy-build`. Check rewritten links, same-origin files and Git status. Prepare can create a hosted preview. Never use prepare, upload, finalize or generic deploy as probes.
3. Test `pfly preview --no-browser --json` twice on a working branch. It can switch branches from clean `main` and refuses to switch a dirty tree. Use a disposable copy with the proposed changes when necessary. Check `local_preview_url`, representative pages, assets and server reuse. If a port is occupied, use a free test port consistently.
4. Run `pfly doctor --json` and `pfly status --json`. Inspect individual checks, warnings, selected remote, remote `main` and expected live URL. Doctor can start Local Preview. Stop only a preview started for testing, using `jigyll down` with matching source and port or the existing adapter's equivalent.
5. Before enabling hosting, verify compatible service versions and that no webhook or CI job deploys on push. Review the whole repository and history a first push would send, even for a site in `docs/`. Treat unverified triggers as a hosting blocker.

Document the three commands in the project's usage notes. Report local
results and outstanding hosting prerequisites separately. Never use
`pfly share` or `pfly publish --json` as a dry run. Even a publication review
can commit local edits.
