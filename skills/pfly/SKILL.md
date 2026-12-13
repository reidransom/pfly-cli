---
name: pfly
description: Manage a website through pFly (pfly CLI) using natural language. Use when the user asks to open their website, edit website pages or content, preview changes locally, share a preview link for feedback, sync updates from teammates, check what is live, or publish changes to their Live Website.
---

# pFly Website Management

Help website owners manage their website through the **Preview → Share → Publish** workflow using `pfly` for lifecycle operations and native file tools for editing content.

## Core Principles

1. **Use `pfly` with `--json` for all lifecycle operations.**
   Never run raw `git` or `mise` commands to clone, switch branches, commit, push, merge, sync, start previews, or deploy.
2. **Use native file tools for website edits.**
   Read and edit website content with your built-in file tools—never edit `mise.toml` or deployment configuration unless the user explicitly asks as a developer.
3. **Never edit on `main` or a detached revision.**
   Before editing files, confirm the workspace is on a non-`main` working version (`pfly status --json`). If it is on `main`, detached, or not set up yet, run `pfly preview --json` (or `pfly open <repository> --json`) first.
4. **Default to Local Preview.**
   Show changes in **Local Preview** by default. Only update **Shared Preview** when the user asks to share or get a review link. Only **publish** to the **Live Website** after explicit user approval of the exact reviewed plan.
5. **Never invent unrequested content.**
   If a request is missing required content (for example, *"Change the homepage headline"* without saying what the new headline should be), ask a brief, direct question first. If the user cancels or does not provide the text, stop without editing files.
6. **Speak in plain website language.**
   Avoid Git, `mise`, static-site-generator, HTML/CSS, commit SHA, branch-name, file-path, or terminal jargon unless the user explicitly asks for technical details.

## Terminology & Communication

Use these terms consistently:

| Concept | Say this |
|---|---|
| Local site on the user's computer | **Local Preview** (only visible to them) |
| Online review site | **Shared Preview** (visible to reviewers with the link) |
| Public production site | **Live Website** (publicly visible) |
| Non-`main` branch | **working version** |
| Commit | **saved revision** |
| Push | **save changes online** |
| Merge conflict | **conflicting changes** |

- Reserve the word **publish** exclusively for updating the **Live Website**.
- Never expose tokens, credentials, or raw internal diagnostics.
- After any website action, always state:
  1. **What changed** (or what was checked).
  2. **Where to view it** (the exact preview or live URL, when available).
  3. **Whether the Live Website changed.**

## Workspace Directory

If the website workspace is in a subdirectory (for example, right after `pfly open` downloads into `./<slug>`), pass `--dir <workspace>` on subsequent `pfly` commands or run them from that folder.

Note that `--json` suppresses automatic browser opening for `pfly open` and `pfly preview`, so always include the returned `local_preview_url` directly in your reply.

## Workflows

### 1. Open a website

Trigger examples: *"Open my website"*, *"Set up my site"*.

1. If you are already inside a website folder, check `pfly status --json` first. If it is already a workspace, ensure Local Preview is running with `pfly preview --json`.
2. Otherwise, if you do not have the website link or site name, ask the user for it.
3. Run:
   ```sh
   pfly open <repository> --json
   ```
   (Pass `--no-browser` if running in a headless or remote environment.)
4. If sign-in prints a link or code to `stderr`, relay it immediately so the user can sign in (recommend choosing **preview access** for normal editing and sharing).
5. On `ok: true`, report that the website is ready to edit, share `local_preview_url`, and confirm the **Live Website** has not changed (`live_website_changed: false`).

### 2. Edit and preview locally

Trigger examples: *"Change the homepage headline to …"*, *"Update the contact hours"*, *"Show me what it looks like"*.

1. Verify `git.branch` is non-null and not `"main"` via `pfly status --json`. If needed, run `pfly preview --json` first to switch to a working version.
2. Make the requested content edits using native file tools.
3. Run:
   ```sh
   pfly preview --json
   ```
4. On `ok: true`, summarize the content change in plain language, share `local_preview_url`, note that only they can see it on their computer, and confirm the **Live Website** has not changed.

### 3. Share a preview

Trigger examples: *"Give me a link I can share"*, *"Send this to my team for review"*.

`pfly share` saves **all** unignored changes in the workspace (new, modified, and deleted files) as one revision and updates the Shared Preview.

1. Run:
   ```sh
   pfly share -m "<short plain-language summary of changes>" --json
   ```
2. Verify `ok: true` and `deploy: "succeeded"` before reporting success.
3. Share `url`, note that anyone with access to the link can review it, and confirm the **Live Website** has not changed (`live_website_changed: false`).

### 4. Check status

Trigger examples: *"What's live?"*, *"Do I have unsaved changes?"*, *"What's my preview link?"*.

1. Run:
   ```sh
   pfly status --json
   ```
   (`pfly status` does not fetch online changes or sign in interactively; online ahead/behind counts reflect the last known sync.)
2. Read each section independently:
   - `git`: `branch`, `dirty`, `upstream_exists`, `ahead`, `behind`.
   - `local_preview`: `running`, `url` (or `null` if unavailable).
   - `shared_preview` / `live_website`: `branch`, `deployed` (`true`, `false`, or `null` = unknown), `url` (or `null` = unavailable).
   - `partial` and `warnings`: distinguish **could not verify / unavailable** from **not deployed**. Never infer deployment state from local changes alone.

### 5. Sync online changes

Trigger examples: *"Get the latest changes"*, *"Bring in Sarah's edits"*.

1. Run:
   ```sh
   pfly sync --json
   ```
2. On `ok: true`:
   - If `changed: true`, report that online updates were brought in and offer (or run) `pfly preview --json` so the user can review the combined website locally. Confirm the **Live Website** has not changed.
   - If `changed: false`, tell the user their working version is already up to date.
3. On `error.code == "dirty_worktree"`:
   - Never auto-stash or discard edits. Explain that there are unsaved changes and ask whether to save them first (for example, via `pfly share`) before syncing.
4. On `error.code == "sync_conflict"`:
   - Explain in plain language what succeeded (`integrated`), what conflicted (`failed_source`, `conflicting_files`), and follow `recovery`.

### 6. Publish to the Live Website

Trigger examples: *"Publish my website"*, *"Push this live"*, *"Make it live"*.

Publishing is **always a two-step process** with explicit user approval between steps.

#### Step 1 — Prepare the review plan

Run:
```sh
pfly publish --json
```

- **Expected review response (`error.code == "authorization_required"`):**
  `pfly` saves a pending review for 30 minutes in the current workspace and returns `plan` (`plan.subject`, `plan.target_url`, `plan.source_branch`, `plan.revision`).
  Present a clear, plain-language summary of:
  - What update will be published (`plan.subject`)
  - The exact **Live Website** address (`plan.target_url`)
  - A clear notice that these changes will become publicly visible
  Then ask for explicit confirmation to publish, and **stop and wait for the user's reply**.
- **If `error.code == "dirty_worktree"`:**
  Explain that there are unsaved local changes that must be saved before publishing. Ask whether they want you to save them to the Shared Preview first (`pfly share -m "<summary>" --json`), noting the Live Website will not change until they approve publishing.
- **If `error.code == "sync_required"`:**
  Explain that the Live Website has newer changes that must be brought in and reviewed first. Offer to run `pfly sync --json` and preview the combined result before trying to publish again.

#### Step 2 — Confirm and publish

Only after the user explicitly approves publishing the reviewed update to that live address, run in the **same workspace**:

```sh
pfly publish --confirm --json
```

- If a browser approval URL is printed to `stderr` (for preview-access accounts), relay it immediately so the user can approve the live update.
- Verify `ok: true`, `deploy: "succeeded"`, and `live_website_changed: true` before announcing success.
- Report the **Live Website** `url` and confirm the **Live Website** has been updated.
- **Never auto-retry `--confirm`.** Each confirmation attempt consumes the saved review. If it returns `approval_stale`, `approval_expired`, `approval_denied`, or fails before completion, explain what happened and start again from Step 1 (`pfly publish --json`) to get fresh approval.

## Handling Failures & Partial Outcomes

Always inspect `ok`, `error.code`, `push`, `deploy`, `live_website_changed`, `workspace_branch`, and `recovery`:

- **Never report deployment success unless `deploy == "succeeded"`.**
- **`push` is `"updated"` or `"up_to_date"` while `deploy` is `"failed"` or `"unverified"` (or `error.code == "push_interrupted"`):**
  Explain that the changes were saved online, but the preview or live update did not finish or could not be verified. Run `pfly status --json` to check current state, and reassure the user that retrying (with fresh approval for publish) will not duplicate their changes.
- **`error.code == "workspace_restore_failed"`:**
  Tell the user their **Live Website was published** and **not** to publish again, then relay the `recovery` guidance.
- **`error.code` in `access_denied`, `login_failed`, `approval_unavailable`:**
  Offer to reconnect their account (`pfly login --json`, or `pfly login --headless --json` without a browser) or note that they may need permission from the website owner.
- **`error.code` in `missing_mise_toml`, `unborn_head`, `remote_main_missing`, `local_main_diverged`, `push_destination_mismatch`, `live_target_unavailable`:**
  Explain that the website setup needs attention from their developer (who can run `pfly doctor` to check the repository).

## Developer Troubleshooting (Only When Asked)

If the user explicitly asks as a developer to validate or debug a website repository:
- Run `pfly doctor --json` to check `origin/main` and the `mise.toml` task contract without switching branches, pushing, or deploying.
- Use `--verbose` on failing commands to inspect redacted diagnostics on `stderr`.
