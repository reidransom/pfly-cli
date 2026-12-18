---
layout: default
title: Usage
description: Open a website, preview edits locally, share previews, sync with teammates, and publish to your live site.
---

## Open your website

In your projects folder, open the repository URL from your developer.

```
pfly open https://r2ware.dev/git/acme.git
```

pFly downloads the site, prepares its tools, creates or reuses a working
version, and opens **Local Preview** in your browser. On Dash, sign in when
prompted (or run `pfly login` first) and choose **preview access** to edit and
share. You can still approve individual live updates later.

Switch into the website folder (`cd acme` above) for the rest of this guide.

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

## Check status

```
pfly status
```

Shows local edits, preview and live URLs, deployed versions, sign-in
permissions, and how far ahead or behind your working version is (based on the
last fetched revisions; run `pfly sync` to pull in online changes). Offline,
pFly shows what it can verify and flags unavailable checks.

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
4. **Keep the terminal open** while pFly updates `main`, runs `deploy`, and returns you to your working version.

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
working revision, live base, and destination still match. On retry or
`approval_stale`, prepare and approve a fresh review. Use separate worktrees
for independent publishing sessions.

Complete any Dash browser approval, wait for `"deploy": "succeeded"` and
`"live_website_changed": true`, and open the returned `url` to verify.

### If publishing stops partway

“Saved your changes online” only confirms the Git push. Check `pfly status` and
the live URL. If deployment failed, repeat `pfly publish` with fresh approval;
pFly deploys the same revision without another commit or push.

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

Commit the website with a root `mise.toml` defining four tasks:

| Task | Purpose |
| --- | --- |
| `preview` | Start Local Preview |
| `local-status` | Report what’s running locally |
| `remote-status` | Report remote status, including `main`’s public URL even before the first release |
| `deploy` | Update the matching Shared Preview or publish `main` to the Live Website. Return `url`, `branch`, and `environment` as JSON. |

pFly passes `PFLY_REVISION`, `PFLY_BRANCH`, and `PFLY_ENVIRONMENT` to `deploy`.
Live deployments also receive the approved `PFLY_TARGET_URL` and, for a
one-time Dash approval, `R2WARE_PUBLISH_INTENT`. Send progress and errors to
stderr. Reserve stdout for the JSON result.

Configure the live hosting target for `main`, push to `origin/main`, and verify:

```
pfly doctor
```

`pfly doctor` verifies `origin/main`, prepares project tools, starts or reuses
Local Preview, checks that its URL is reachable, and runs both status tasks.
It checks that `deploy` exists without running it. Once it passes, give
the owner the repository URL. On Dash, they can start with preview access and
create the Shared Preview on first share without an API token.
