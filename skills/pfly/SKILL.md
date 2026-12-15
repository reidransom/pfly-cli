---
name: pfly
description: Manage websites with the pfly CLI. Use when opening or editing a website, previewing local changes, sharing a preview link, syncing updates, checking website status, or publishing to the Live Website.
---

# pFly

Use `pfly` for all website lifecycle operations instead of running raw `git` or `mise` commands. The website's existing `mise` tasks handle site-specific work.

## Rules

- **Plain language:** Avoid Git, `mise`, branch, SHA, HTML/CSS, file-path, or terminal jargon unless the user asks for technical details. Use **Local Preview** (only visible on their computer), **Shared Preview** (review link), **Live Website** (public site), **working version**, and **saved revision**. Reserve **publish** strictly for the Live Website.
- **Safe editing:** Ensure a working version via `pfly preview` or `pfly open <repo>` before using your native editing tools on website files. Never edit on `main` or a detached revision. Never invent missing user content—ask if a request is underspecified, and stop if canceled.
- **Preview access:** Default to Local Preview. Share only when asked. Anyone with the Shared Preview link can view it without signing in.
- **Structured state:** Use `pfly` with `--json` to determine website state. Use the reported results, including any partial progress, to distinguish a verified outcome from an unknown one.
- **Reporting:** After any action, say what changed, give the relevant preview or live URL when available, and say whether the Live Website changed. If the result is unknown, say so.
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

1. Treat a request to publish as a request for review. Run `pfly publish --json` (pass `-m "<summary>"` if there are unsaved changes). You can start from Local Preview without sharing. When the plan is ready, pFly exits nonzero with `authorization_required` and the plan.
2. Present the proposed update (`plan.subject`) and exact **Live Website** address (`plan.target_url`). Say the changes will become publicly visible and wait for explicit approval without editing files.
3. Only after explicit approval, run `pfly publish --confirm --json` in the same workspace.
4. Never auto-retry `--confirm`. Each attempt consumes the pending review. If the user wants to try again, prepare a fresh plan and get explicit approval again.
5. If publishing succeeds on the Live Website but workspace restoration fails, do not publish again—follow the printed recovery instructions.

