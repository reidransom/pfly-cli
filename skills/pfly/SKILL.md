---
name: pfly
description: Manage a pFly website with the pfly CLI. Use when opening or editing a website, previewing changes, sharing a review link, syncing edits, checking website status, or publishing to the Live Website.
---

# pFly

Use `pfly` for website operations. Leave Git, account credentials, tool setup and site tasks to pFly and the website. Use your native editing tools for content changes.

## Work with the owner

- Use **Local Preview**, **Shared Preview**, **Live Website**, **working version** and **saved revision**. Reserve “publish” for the Live Website. Keep commands, paths, code, revision IDs and hosting details out of the conversation unless requested.
- Ask for missing details such as the website address or replacement text. If a question is cancelled or goes unanswered, pause and wait for the owner.
- Explain what changed, where to see it and whether the Live Website changed. Use the URL returned by pFly. If the outcome is unknown, say so.

## Open, edit and preview

Prefer `--json` for state. Read the single stdout result even on a nonzero exit. Monitor stderr and promptly relay sign-in and approval links to the owner. Use `--no-browser` in headless sessions.

1. For a new website, run `pfly open <repo> --json`. Use the returned `workspace` for later commands, or pass it with `--dir`. In an existing website, run `pfly preview --json`.
2. Before editing, verify that the command succeeded and returned a working `branch` other than `main`. Stop on a missing or detached branch. Preserve existing edits.
3. Edit the requested files. Default to Local Preview on the owner's computer. Give the owner the `local_preview_url` and check the result when possible.

## Share, sync and check status

- Only when asked to share, run `pfly share -m "<summary>" --json`. It saves all unignored changes, including deletions. Check for unrelated edits first. Anyone with the Shared Preview link can view it without signing in.
- Use `pfly status --json` to check local edits, access and hosted state. Check warnings even on success. Treat unavailable results as unknown.
- Use `pfly sync --json` to bring in online changes. On conflict, explain which edits need attention and follow pFly’s recovery guidance. Never stash or discard the owner's work.

## Publish

1. Treat a request to publish as a request for review. Run `pfly publish --json` directly from the working version. Sharing is optional. Review all unignored edits first because pFly may save them locally. Use `-m "<summary>"` to describe those edits.
2. A nonzero exit with `error.code` equal to `authorization_required` and a `plan` means review is ready. Describe the proposed update using `plan.subject` and the exact **Live Website** address from `plan.target_url`. Explain that visitors will see it. Wait for explicit approval of this update at this address. Pause on any other error.
3. Only after approval, run `pfly publish --confirm --json` in the same workspace. Each attempt consumes the review. A new review replaces the previous one. If edits intervene, the review expires after 30 minutes, or pFly reports `approval_stale`, start a fresh review and ask again.
4. Check `deploy`, `live_website_changed` and `url`. A successful online save alone does not establish publication. If deployment succeeded and workspace restoration failed, report the live update and follow recovery guidance without republishing. For an unverified result or a null live-change flag, check status and the live page before considering a retry. Every retry requires fresh review and approval.
