---
layout: default
title: Usage
description: Open a website, preview edits locally, share previews, sync with teammates, and publish to your live site.
---

## Open your website

Only open websites from developers you trust. Setup and preview run the
project's code on your computer. In your projects folder, open the
repository URL from your developer.

```
pfly open https://r2ware.dev/git/acme.git
```

pFly downloads the site, prepares its tools, creates or reuses a working
version, and opens **Local Preview** in your browser. On Dash, sign in when
prompted (or run `pfly login` first) and choose **preview access** to edit and
share. You can still approve individual live updates later.

Switch into the website folder (`cd acme` above) for the rest of this guide.

### Keep Forgejo or GitHub as `origin`

`pfly open` sets up `origin` for you. If you already have a checkout with
`origin` on Forgejo or GitHub, add a separate `pfly` remote for Dash. Sign in
with `pfly login` if needed. Replace the example URL below with the exact
`PFLY_REPOSITORY` URL from the site's root `mise.toml`.

```sh
git remote add pfly https://r2ware.dev/git/acme.git
git fetch pfly
pfly doctor
```

In this setup, `pfly doctor`, `status`, `sync`, `share` and `publish` use
`pfly` for the website. Sharing preserves your working branch's existing
upstream (such as `origin/preview`). If it has none, sharing sets it to
the corresponding branch on `pfly`. Keep the default fetch mapping for
`pfly`. pFly refuses to push if that mapping would update tracking refs
outside `refs/remotes/pfly/`.

To publish, your working branch must include `pfly/main`. An existing local
`main` must equal `pfly/main` or be its ancestor. Publishing creates or
fast-forwards local `main` to the reviewed revision even if it tracks
`origin/main`. The push updates only `pfly/main`.

### Git on Linux arm64

pFly reuses working Git on Linux arm64. If setup reports `git_missing` and
asks you to install Git, use your distribution's package manager to install
the `git` package (for example, `sudo apt install git` on Debian or Ubuntu).
pFly does not run the package manager. Verify Git with `git --version`, then
retry the same pFly command. If an old mise shim hides the package's Git,
check the installed executable directly (for example, `/usr/bin/git --version`).

### Sign in to Dash on Linux

On a desktop, run `pfly login` from your normal user session. Approve the
sign-in in your browser. The Git credential helper saves the session in your
unlocked default Secret Service keyring (for example, GNOME Keyring) over the
user session D-Bus. Later pFly commands can reuse it from that session.

On an SSH or headless machine, run `pfly login --headless`. Open the printed
approval link in a browser on another device, enter the printed code if needed,
and approve while the command is running. Headless mode skips opening a browser;
it still needs a user session D-Bus and an unlocked default Secret Service
keyring. Run later commands as the same user with access to that keyring. There
is no credential-file fallback.

If you see `OS keyring operation failed`, make sure the session can reach its
Secret Service and unlock the default keyring, then retry `pfly login`. On a
headless machine, arrange for the user session bus and keyring to be running
and unlocked before starting pFly. On other Linux architectures, if setup
cannot download portable Git, install Git from your distribution and retry.

Run `pfly logout` from the session that can access your keyring to remove the
local credential and account metadata. To connect again, run `pfly login`.
Logout is local; ask your Dash administrator to revoke the server session if
the credential or machine is lost. pFly keeps only account details such as
name, email, and access scope in
`${XDG_STATE_HOME:-$HOME/.local/state}/pfly/auth.json`. Keep sign-in links and
codes private: they are printed on purpose so you can complete approval.

## Edit and preview

Open the website folder in your editor, save your changes, and check them in
Local Preview. Only you can see local edits. Reopen the preview anytime:

```
pfly preview
```

## Share a preview

When your edits are ready for feedback, share them. Sharing saves **all
unignored changes** in the folder, including new and deleted files.

```
pfly share -m "Update the homepage headline"
```

Anyone with the **Shared Preview** link can view it without signing in. On Dash,
the first share from the default working version creates the preview automatically.
Run `pfly share` again to update the same link. Visitors to the Live Website
still see the previous release.

## Sync with another editor

Save any local edits first, then pull in updates from teammates and the live
branch:

```
pfly sync
```

Review the merged result in Local Preview. If edits conflict, pFly lists the
affected files and which updates succeeded. Resolve conflicts with your
teammate before sharing again.

Sync reads the repository setting from the root `mise.toml` without requiring
deployment tasks. If the file or `PFLY_REPOSITORY` is absent, sync uses
`origin`. An unreadable or invalid file or repository declaration stops sync
before it contacts either remote.

## Check status

```
pfly status
```

Shows local edits, preview and live URLs, deployment status, last known
sign-in permissions, and how far ahead or behind your working version is
based on the last fetched revisions. Run `pfly sync` to pull in online changes.

Status uses installed tools and already trusted configuration. It never
installs tools, changes trust, starts an interactive login or publishes.
When offline or signed out of Dash, check the warnings alongside the local
results. Run `pfly login` separately to sign back in. To check a particular
Dash deployment, [inspect its upload](#if-publishing-stops-partway).

## Publish your website

Run `pfly publish` from your working version (usually `preview`) to review and
deploy to the public site. Sharing first is optional—if you have unsaved edits,
`pfly publish` saves all unignored changes as a local revision before asking you
to confirm. Pass `-m` to describe the update. For agents or scripts, see
[Publish with JSON](#publish-with-json).

### Publish from a terminal

```
pfly publish -m "Update the homepage headline"
```

1. Check the working version, short revision ID, summary, and **Live Website** address. If prompted, run `pfly sync`, review the result, and try again.
2. At `Publish this revision to the Live Website? [y/N]`, enter **`y`** (pressing Enter cancels while keeping any saved local revision).
3. On Dash with preview access, approve the update in your browser or via the printed link. With publish access, publishing continues immediately.
4. **Keep the terminal open** while pFly updates `main`, deploys the reviewed revision, and returns you to your working version.

Wait for **“Your Live Website has been published.”** Then check the printed URL.

### Publish with JSON

Prepare a review plan:

```
pfly publish --json
```

This exits nonzero with `authorization_required` and saves one pending review
per worktree in Git metadata for 30 minutes (a new review replaces the old one).
Present `plan.subject` and `plan.target_url` for explicit approval, then confirm
from the same worktree:

```
pfly publish --confirm --json
```

Each confirmation attempt consumes the saved review and verifies that the
working revision, live base, remote name and destination URL still match.
Prepare a fresh review if you change remotes, upgrade from a version that
only supported `origin`, or see `approval_stale`. Use separate worktrees for
independent publishing sessions.

Complete any Dash browser approval, wait for `"deploy": "succeeded"` and
`"live_website_changed": true`, and open the returned `url` to verify.

### If publishing stops partway

“Saved your changes online” only confirms the Git push. If a Dash share or
publication was interrupted, keep the reported `upload_id`. Substitute it
for the example UUID below, even if pFly has returned to another branch.

```sh
pfly status --upload 7ce8d243-dbad-4e16-85ba-4c0ff94527f9
```

This read-only check uses fresh access to that upload. With `--json`, look
at `outcome`. Only `state: committed` with `result: succeeded` confirms that
attempt. Ordinary `pfly status` shows current state, which can change with
later deployments.

If the result is pending or unknown, wait and check again. Dash checks
interrupted publications independently, even after the terminal closes or
access expires. For persistent uncertainty, give the operator any reported
`upload_id`, `operation_id` and `manifest_id`. Avoid repeating the deployment
while the outcome is unclear.

After a definite failure, fix the problem and explicitly run `pfly share` or
review a fresh `pfly publish` plan. A one-time Dash approval is spent when
Dash issues deployment access, even if the reply is lost or the build
fails. A new attempt needs fresh approval. If `main` already has the
reviewed revision, pFly can publish without another commit or push.

If deployment succeeded but pFly couldn’t return to your working version, the
release is already live. Follow the recovery instructions instead of publishing
again.

## Environments

| Website | Who sees it | How it updates |
| --- | --- | --- |
| Local Preview | You, on your computer | Save edits (`pfly preview` to reopen) |
| Shared Preview | Anyone with the link | `pfly share` |
| Live Website | Your visitors | `pfly publish` and confirm |

## AI agents

### Install the pFly skill

Install the `pfly` CLI and either [Claude Code](https://code.claude.com/docs/en/setup)
or [OpenCode V2](https://opencode.ai/docs/). The pFly platform archives contain
only the CLI. Get `skills/pfly/SKILL.md` from the version of the
[pFly source](https://github.com/reidransom/pfly-cli/releases) that matches
your CLI. Use a checkout or the release's **Source code** download.
Run the copy command below from the root of that source tree.

**Claude Code** ([skill discovery](https://code.claude.com/docs/en/skills#choose-where-skills-load)):

```sh
mkdir -p "$HOME/.claude/skills/pfly"
cp skills/pfly/SKILL.md "$HOME/.claude/skills/pfly/SKILL.md"
```

Start `claude` in your website folder. Claude Code discovers the skill
automatically. Use `/skills` to see it or `/pfly` to invoke it directly.

**OpenCode V2** ([skill discovery](https://opencode.ai/docs/skills#discovery)):

```sh
skill_dir="${XDG_CONFIG_HOME:-$HOME/.config}/opencode/skills/pfly"
mkdir -p "$skill_dir"
cp skills/pfly/SKILL.md "$skill_dir/SKILL.md"
```

Start `opencode` in your website folder. OpenCode discovers the skill
automatically. To load it explicitly, include `@pfly` in your prompt.
If you already installed the Claude Code copy, OpenCode discovers that
directory too, so you can use the same copy for both agents.

### Ask your agent to edit your website

Open the website folder in your coding agent and tell it where to show changes
and when to pause for review:

> Change the homepage headline to “Spring classes are open.” Show me the
> result locally and wait for my feedback.

| Ask your agent | What it does |
| --- | --- |
| “Show me my changes.” | Runs `pfly preview` |
| “Give me a link for the team.” | Runs `pfly share` and returns the URL |
| “Bring in Sarah’s edits.” | Runs `pfly sync` |
| “What’s live?” | Reads `pfly status --json` |
| “Prepare this for publication.” | Runs `pfly publish --json` and shows the plan |
| “I approve this revision for that live URL. Publish it.” | Runs `pfly publish --confirm --json` in the same worktree and returns the live URL |

All commands support `--json`. Before running the
[confirmation command](#publish-with-json), the agent must show the proposed
update and destination and get your explicit approval.

If Dash needs browser approval, pFly opens the review in your local browser when
available. In a headless chat, use a session that stays running and supports
reading background command output (such as Claude Code with background Bash
enabled or OpenCode with a running server). The agent should send the Dash
review link while the confirmation is waiting. Open it and approve the reviewed
update yourself, then keep the session open until the agent reports the result.

## Developer setup

Commit a regular `mise.toml` file at the repository root. pFly parses the
TOML directly to discover task names, environment declarations and
dependencies. Discovery runs no mise commands, templates or scripts.
Define each task with a `run` command in this file. Inherited tasks, file
tasks and aliases cannot supply a required task. Choose exactly one of the
two deployment contracts below.

### Shared tasks

| Task | What to do | Example stdout |
| --- | --- | --- |
| `preview` | Start or reuse Local Preview and wait for it to be reachable | `{"running":true,"url":"http://127.0.0.1:4000/"}` |
| `local-status` | Check Local Preview without starting it | `{"running":false}` or the running result above |
| `remote-status` | Read Shared Preview and Live Website status | Return the snapshot below |

Before the first release, report the configured `main` URL with `deployed`
set to `false`. Use `null` for an absent preview.

```json
{
  "shared_preview": null,
  "live_website": {"branch":"main","url":"https://example.org","deployed":false,"state":"ready"}
}
```

When a preview exists, use the same fields for it. Prefer the enabled
preview matching the attached working branch (`PFLY_BRANCH` when present)
over the standard `preview`. Status, doctor and publication review use this
same task. Report unavailable checks with a `warning:` on stderr. Publication
requires a verified live address distinct from the preview and stops on
warnings or degraded live status.

Write one JSON object with unique keys to stdout for each task with a
result. Keep output small (64 KiB per stream), send progress and diagnostics
to stderr and exit nonzero on failure. Never print credentials.

For both contracts pFly supplies `PFLY_REVISION`, `PFLY_BRANCH` and
`PFLY_ENVIRONMENT` to deployment tasks. Sharing uses the saved working
branch and `preview`. Publishing uses `main` and `live` and also supplies
the approved `PFLY_TARGET_URL`. Keep these variables out of project settings.

### Generic providers

Add one `deploy` task. Omit `PFLY_REPOSITORY` and all four managed phases.
The task builds and publishes the specified revision using the provider's
own credentials. It checks the destination before publishing and returns
the public URL, branch and environment.

```json
{"url":"https://preview.example.org","branch":"preview","environment":"preview"}
```

A generic provider needs no Dash account or exchange. pFly provides no
hosting credentials. The provider can use its usual environment variables.

### Dash-managed sites

Declare `PFLY_REPOSITORY` as a literal string in the root `[env]` table.
This is the only project-defined `PFLY_*` setting. Use the canonical HTTPS
URL on `r2ware.dev` or a subdomain, including a non-default port if needed
and the exact path `/git/<site>.git`. Omit credentials, queries and fragments.
The Git service address and the reviewed Live Website address serve
different purposes.

Exactly one of `origin` and [the optional `pfly` remote](#keep-forgejo-or-github-as-origin)
must match that declaration. The matching remote must have one effective
fetch URL and one effective push URL, both identical to `PFLY_REPOSITORY`
after Git URL rewrites. If both match, remove the duplicate. If neither
matches, you can still run Local Preview. pFly never rewrites the remote
or falls back to an ambient API key. It checks the binding before deployment
setup, saving, pushing and requesting access. Changes to the root file or
destination invalidate the review.

Use all four phases below and omit `deploy`. After verifying the pushed
revision, pFly requests **one deploy grant** through `git-credential-r2ware`.
The earlier of `--timeout` (default ten minutes) and grant expiry limits
the work. A grant lasts at most 600 seconds and ends by any one-time
approval deadline. Refreshing a Git session cannot extend it.

| Task | Responsibility | Required stdout |
| --- | --- | --- |
| `deploy-prepare` | Validate the exact destination and get the authorized CDN prefix in one request. Only a missing standard `preview` can be created. Enable custom previews first. | `{"cdn_url":"https://cdn.example.org/example/preview/assets-rev/"}` |
| `deploy-build` | Build once and rewrite assets using `PFLY_CDN_URL`. Keep generated files ignored by Git. | No result required |
| `deploy-upload` | Compare and transfer the built files without activating them | `{"upload_id":"7ce8d243-dbad-4e16-85ba-4c0ff94527f9"}` |
| `deploy-finalize` | Publish the confirmed `PFLY_UPLOAD_ID` without scanning or uploading again | Exactly `url`, `branch`, `environment`, `upload_id`, `operation_id` and `manifest_id` |

After the build, pFly checks the attached branch, saved revision, clean tree
(including untracked files) and effective URLs locally. After upload it
rechecks these and compares the revision with a fresh remote tip before
asking the helper to confirm the original grant and upload. A failure stops
the sequence. The checks cannot detect later edits or prove that arbitrary
builds are reproducible. Dash verifies the remote tip again before activation.

The transfer keeps the same lowercase UUID v4 (`upload_id`) through
confirmation, publication and inspection. The publication has a separate
`operation_id` UUID. The `manifest_id` is the lowercase SHA-256 digest of
the canonical manifest, which contains the upload ID.

### Credential boundaries

Treat mise, all project scripts and build tools as trusted code running as
your user. Separate processes limit credential inheritance. They provide
no sandbox against programs running as the same user.

- Only the Git helper manages Git access and refresh tokens and contacts
  the Git authentication endpoints. pFly never calls its Git `get` action
  directly. Only an actual one-time live push carries the approval header.
  The helper receives the approval ID on stdin for grant issuance.
- Managed setup, installation and tasks start with an allowlist of system
  and tool variables. pFly removes inherited `PFLY_*`, Git intent and
  hosting credentials, including custom API keys. Avoid dotenv imports,
  secret settings, reserved overrides and shell tracing.
- Only `remote-status`, `deploy-prepare`, `deploy-upload` and `deploy-finalize`
  receive `PFLY_API_TOKEN`, `PFLY_API_ORIGIN` and `PFLY_SITE`. Status gets its
  own read grant lasting up to 30 seconds. Only explicit upload inspection
  also gives status `PFLY_UPLOAD_ID`. No task receives a Git approval or
  `grant_id`. Keep credentials out of arguments, logs, notices and saved plans.
- Keep credentialed tasks independent. They cannot depend on or invoke
  other mise tasks. Local tasks and the build may use ordinary, statically
  resolvable root helpers. Never link workflow tasks through dependencies,
  post-dependencies, aliases or intermediate tasks.

### Takeoff integration

The site chooses the tools and arguments. pFly runs the named tasks and
doesn't read `project.toml` or invoke Takeoff directly. This root `mise.toml`
example uses Jigyll and a site-owned `scripts/build` executable that takes
the CDN prefix and writes the finished website to `_site/`.

```toml
[tools]
"github:reidransom/pfly-cli" = "latest"
"github:reidransom/jigyll" = { version = "latest", matching = "jigyll" }
"github:reidransom/takeoff" = { version = "latest", matching = "takeoff-v" }

[env]
PFLY_REPOSITORY = "https://r2ware.dev/git/example.git"

[tasks.preview]
run = "jigyll up --json"

[tasks.local-status]
run = "jigyll status --json"

[tasks.remote-status]
run = 'takeoff site-status --json --api-key-env PFLY_API_TOKEN --url "$PFLY_API_ORIGIN" --expect-site "$PFLY_SITE" ${PFLY_BRANCH:+--branch "$PFLY_BRANCH"} ${PFLY_UPLOAD_ID:+--upload "$PFLY_UPLOAD_ID"}'

[tasks.deploy-prepare]
run = 'takeoff prepare-deploy --json --api-key-env PFLY_API_TOKEN --url "$PFLY_API_ORIGIN" --expect-site "$PFLY_SITE" --branch "$PFLY_BRANCH"'

[tasks.deploy-build]
run = './scripts/build "${PFLY_CDN_URL:?}" >&2'

[tasks.deploy-upload]
run = 'takeoff upload --json --api-key-env PFLY_API_TOKEN --url "$PFLY_API_ORIGIN" --expect-site "$PFLY_SITE" --branch "$PFLY_BRANCH"'

[tasks.deploy-finalize]
run = 'takeoff finalize --upload "$PFLY_UPLOAD_ID" --json --api-key-env PFLY_API_TOKEN --url "$PFLY_API_ORIGIN" --expect-site "$PFLY_SITE" --branch "$PFLY_BRANCH"'
```

Configure the matching site in `project.toml` in the tasks' working
directory. This example puts revisioned assets under `_site/assets-rev/`.

```toml
[takeoff.default]
site = "example"
directory = "./_site"
cdn_prefixes = ["assets-rev/"]
```

`--expect-site` checks that site before network access. `--api-key-env`
passes a variable name. Takeoff reads only the selected token. With an
upload selector, `remote-status` adds `outcome` with `upload_id`, the
original `branch`, nullable `operation_id`, `state` and `result`.

Standalone Takeoff also works in an archive or CI job. For an existing
enabled preview, set `TAKEOFF_API_TOKEN` through a secret store and run
`takeoff push --branch preview` from the configured project. No pFly,
helper, Git checkout or task grant is needed. Select `--branch` or set
`branch` on the target. `takeoff site-status --json` works without a branch.
For a standalone upload, inspect with `takeoff status --branch preview
--upload <uuid>` before considering `takeoff recover --branch preview
--upload <uuid>`. These commands cannot take over a managed deployment.

### Verify before enabling a site

Check each managed site separately. Record compatible versions of Dash and
its schema, Walgit, `takeoffd`, the Git credential helper, pFly, Takeoff,
mise and the site's build tools. The hosting components use one website
protocol version 1 schema. There is no mixed-version fallback or conversion
of old approvals or uploads.

Verify that no Dash webhook, CI job or other independent deployment runs
on push. **An enabled or unverified trigger blocks enablement.** A push
alone must never publish. Local fixture results cannot establish production
readiness.

With `main` on the website remote and its live URL configured, sign in for
a managed site and check the workspace before the first release.

```sh
pfly doctor
pfly status
```

Doctor checks the root contract and `main` on the selected remote, prepares
tools, starts or reuses Local Preview, probes its URL and runs both status
tasks. It runs no deploy task or phase. Verify that status shows the
expected live URL even before publication.
