---
name: pfly
description: Manage a pFly website with the pfly CLI. Use when opening or editing a website, previewing changes, sharing a review link, syncing edits, checking website status, or publishing to the Live Website.
---

# pFly

Use `pfly` for all website operations and native editing tools for content changes. Leave credentials and site tasks to pFly. Never run raw Git or mise commands on a website, even to inspect changes.

## Work with the owner

- Use **Local Preview**, **Shared Preview**, **Live Website**, **working version** and **saved revision**. Reserve “publish” for the Live Website. Unless asked for technical details, omit commands, paths, code, Git, mise, branch names, revision IDs and hosting details from every reply.
- When the address is missing, simply ask “What’s your website address?” After opening, say “Your website is open in [Local Preview](URL). Your Live Website hasn’t changed.” Use the actual preview URL.
- Ask for missing details such as the website address or replacement text. If a question is cancelled or goes unanswered, pause and wait for the owner.
- Explain what changed, where to see it and whether the Live Website changed. Use the URL returned by pFly. If the outcome is unknown, say so.

## Linux arm64 setup

Follow these steps only when `pfly open`, `preview`, `doctor`, or `login` returns `git_missing` with the Linux arm64 package manager message. If a status or workspace error tells you to run `pfly open`, follow that guidance.

Read `/etc/os-release` to identify the distribution. If permitted, install its `git` package using the distribution's package manager. Make only one attempt. Use the runner's normal approval prompt when available.

- **Denied or waiting for approval or interaction:** End the turn immediately. Make no more tool calls, including questions, checks or retries. Ask in your reply, “May I install Git so I can open your website?” Adapt the request to the blocked step. Wait for explicit approval. Never ask for credentials in chat.
- **Installation succeeded:** Verify Git with `git --version`. If a mise shim hides the installed executable, check it directly (for example, `/usr/bin/git --version`). Then rerun the original pFly command with the same arguments.

## Open, edit and preview

Prefer `--json` for state. Read the single stdout result even on a nonzero exit. Monitor stderr and promptly relay sign-in and approval links to the owner. Use `--no-browser` in headless sessions.

1. For a new website, run `pfly open <repo> --json`. Use the returned `workspace` for later commands, or pass it with `--dir`. In an existing website, run `pfly preview --json`.
2. Before editing, verify that the command succeeded and returned a working `branch` other than `main`. Stop on a missing or detached branch. Check `pfly status --json` for pre-existing edits and preserve them.
3. Edit the requested files. Default to Local Preview on the owner's computer. Give the owner the `local_preview_url` and check the result when possible.

## Share, sync and check status

- Check `pfly status --json` and your editor’s change list for unrelated edits before sharing or publishing. If you cannot account for existing edits, ask the owner before including them.
- Only when asked to share, run `pfly share -m "<summary>" --json`. It saves all unignored changes, including deletions. Anyone with the Shared Preview link can view it without signing in.
- Use `pfly status --json` to check local edits, access and hosted state. Check warnings even on success. Treat unavailable results as unknown.
- If a share or publication is uncertain and pFly returned an `upload_id`, run `pfly status --upload <uuid> --json` with that ID. Check `outcome` even if the working version has changed. Only `committed` with `succeeded` confirms that attempt. For pending or unknown results, report the uncertainty and check again later. Dash reconciles interrupted publications independently. Never infer the original result from current website status or retry an uncertain deployment.
- Use `pfly sync --json` to bring in online changes. On conflict, explain which edits need attention and follow pFly’s recovery guidance. Never stash or discard the owner's work.

## Publish

1. Treat a request to publish as a request for review. Run `pfly publish --json` directly from the working version. Sharing is optional. Review all unignored edits first because pFly may save them locally. Use `-m "<summary>"` to describe those edits.
2. A nonzero exit with `error.code` equal to `authorization_required` and a `plan` means review is ready. Show the exact update summary (`plan.subject`) and **Live Website** address (`plan.target_url`). Explain that the change will become public. Wait for explicit approval of this update at this address without editing files. Pause on any other error.
3. Only after approval, run `pfly publish --confirm --json` once in the same workspace. Let pFly open the review in the owner's browser when available. For headless confirmation, follow the steps below. Each attempt consumes the review. A new review replaces the previous one. If edits intervene, the review expires after 30 minutes, or pFly reports `approval_stale`, start a fresh review and ask again.
4. On a direct success, check that `deploy` is `"succeeded"` and `live_website_changed` is `true` before reporting publication at the returned `url`. A successful online save alone does not establish publication. If deployment succeeded and workspace restoration failed, report the live update and follow recovery guidance without republishing. For an unverified result or a null live-change flag, follow the status checks above. Dash spends a one-time approval when it issues deployment access, even if the build fails. Every retry requires fresh review and approval.

### Headless Dash approval

1. Before confirming, verify that the session can keep a background job alive and read its output while it runs. If it cannot, stop and offer a session with those capabilities or a local browser.
2. Run the confirmation command with `--no-browser` in the agent's native background shell. In Claude Code, set Bash `run_in_background: true` and use `Read` on the returned output path. In OpenCode, set `shell` `background: true` and use `read` on its returned output file. Keep the session or server alive and use its managed output.
3. If pFly prints a Dash review URL, send that exact URL to the owner immediately, without other diagnostics. Explain that publication is pending, ask them to review and approve it in their browser, and yield the turn while the job runs. Never approve on their behalf.
4. Read the completion notification and final JSON from the same job. If the job is lost, report the uncertainty and check status. Never automatically retry `--confirm`.
