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

## Linux arm64 setup

When `pfly open`, `preview`, `doctor`, or `login` returns `git_missing` with the Linux arm64 package-manager message, handle the setup before continuing. A status or workspace error that tells you to run `pfly open` is a different case: follow its guidance.

1. Read `/etc/os-release` to identify the distribution. Use its system package manager to install the released `git` package from the distro repositories if permitted.
2. Use the agent's normal approval prompt when available. If installation is denied or needs approval or interaction you cannot obtain, stop and ask for that specific step in your reply. Do not look for another way to install after a denial or ask for passwords or other credentials in chat.
3. Verify Git with `git --version`. If an unresolved mise shim hides the distro executable, verify the installed binary directly (for example, `/usr/bin/git --version`). Then rerun the original pFly command with the same arguments and continue the requested workflow.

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
3. Only after explicit approval, run `pfly publish --confirm --json` once in the same workspace. Let pFly open the review in the owner's browser when available.
4. In a headless session, add `--no-browser` and use the agent's native background shell so you can reply while pFly waits for Dash. In Claude Code, set Bash `run_in_background: true` and use `Read` on the output path returned by Bash. In OpenCode, set `shell` `background: true` and use `read` on its returned output file. Keep the same session or server alive for the job. Use its managed output instead of creating your own logs or detaching the process.
5. If the running job prints a Dash review URL, send that exact pFly URL to the owner in chat immediately. Ask the owner to review and approve it in their browser. Say publication is still pending, and yield the turn; do not wait for the job to finish before sending the link. Do not approve in the browser on the owner's behalf or include other diagnostic output. If this client cannot keep the job alive and read its output while it runs, stop before starting headless confirmation and offer a session with those capabilities or a local browser.
6. Wait for the **same** job's completion notification and final JSON. Report success only when it reports `deploy: "succeeded"` and `live_website_changed: true`. If the job is lost or its outcome is unclear, say so and check status; never auto-retry `--confirm`. A new attempt needs fresh review and explicit approval. If publication succeeded but workspace restoration failed, follow the printed recovery instructions.

