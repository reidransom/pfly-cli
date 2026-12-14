---
name: pfly
description: Manage websites with the pfly CLI. Use when opening a website, previewing local changes, sharing a preview link, syncing updates, checking website status, or publishing to the Live Website.
---

# pFly

Use `pfly` for all website lifecycle operations instead of running raw `git` or `mise` commands.

## Rules

- **Plain language:** Avoid Git, `mise`, branch, SHA, HTML/CSS, file-path, or terminal jargon unless the user asks for technical details. Use **Local Preview** (only visible on their computer), **Shared Preview** (review link), **Live Website** (public site), **working version**, and **saved revision**. Reserve **publish** strictly for the Live Website.
- **Safe editing:** Never edit files on `main` or a detached revision; ensure a working version via `pfly preview` or `pfly open <repo>` first. Never invent missing user content—ask if a request is underspecified, and stop if canceled.
- **Reporting:** After any action, report what changed, the preview or live URL, and whether the Live Website changed. Never report deployment success if `pfly` failed.
- **Workspace & prompts:** Pass `--dir <workspace>` when running outside the website folder and `--no-browser` in headless environments. Relay any sign-in or browser approval link printed by `pfly` immediately.
- **Failures & conflicts:** Never stash or discard unsaved local edits; follow `pfly`'s printed recovery guidance and distinguish unavailable status from not deployed.

## CLI Reference

| Command | What it does |
|---|---|
| `pfly open <repo>` | Bootstraps tools, signs in if needed, clones/reuses `./<slug>` on a non-`main` working version, and opens Local Preview. |
| `pfly preview` | Ensures a non-`main` working version and opens Local Preview. Leaves Live Website unchanged. |
| `pfly share -m "<summary>"` | Optional: saves all unignored workspace changes as one revision, saves them online, and updates Shared Preview. Leaves Live Website unchanged. |
| `pfly sync` | Fetches and brings online changes into a clean working version. Never pushes or deploys. |
| `pfly status` | Reports local edits, ahead/behind counts (without fetching), sign-in access, Local Preview, Shared Preview, and Live Website. |
| `pfly publish [-m "<summary>"]` | Saves any unsaved local changes into a revision, prepares a 30-minute pending review in the current workspace, and prints the proposed revision and Live Website address. |
| `pfly publish --confirm` | Consumes the pending review from the same workspace (requiring no new edits since review), updates `main`, deploys to the Live Website, and returns to the working version. |
| `pfly login [--headless]` / `pfly logout` | Connects or disconnects the user's account. |
| `pfly doctor` | Developer check for `origin/main` and `mise.toml` tasks; never switches branches, pushes, or deploys. |

## Publishing Flow

1. Run `pfly publish` (pass `-m "<summary>"` if there are unsaved changes; `pfly share` is optional if the user does not need a Shared Preview link).
2. Present the proposed update and exact **Live Website** address to the user, note that changes will become publicly visible, and wait for explicit approval without editing files.
3. Only after explicit approval, run `pfly publish --confirm` in the same workspace.
4. Never auto-retry `--confirm`; each attempt consumes the pending review—if approval is stale, expired, denied, or publishing fails, run `pfly publish` again for fresh approval.
5. If publishing succeeds on the Live Website but workspace restoration fails, do not publish again—follow the printed recovery instructions.

