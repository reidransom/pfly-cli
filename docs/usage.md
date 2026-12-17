---
layout: guide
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

Install the CLI first. The release archives contain the binary. Get
`skills/pfly/SKILL.md` separately from the matching version of the
[pFly source](https://github.com/reidransom/pfly-cli/releases) using the
**Source code** download or a checkout. From the source folder, run the
commands for your agent.

**Claude Code**

```sh
mkdir -p ~/.claude/skills/pfly
cp skills/pfly/SKILL.md ~/.claude/skills/pfly/
```

**OpenCode**

```sh
mkdir -p ~/.config/opencode/skills/pfly
cp skills/pfly/SKILL.md ~/.config/opencode/skills/pfly/
```

Start a fresh session. In Claude Code, type `/pfly` to find the skill.
In OpenCode, ask “Which skill can you use to manage my pFly website?”
Look for `pfly`. If you use both agents, OpenCode also reads the Claude Code
location by default, so one copy there is enough.

### Work with your agent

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
