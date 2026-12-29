---
name: pfly
description: Manage a pFly website. Use for explicit initialization, opening or editing a website, selecting a version with Git, previewing, sharing a stable review link, syncing, checking status or publishing to the Live Website.
---

# pFly

Use Git to inspect the owner's work and select the requested source. Use pFly for the website workflow. Never ask the owner to type Git commands. Leave credentials and project task execution to pFly.

## Work with the owner

- Say **Local Preview**, **Shared Preview**, **Live Website**, **working version** and **saved revision**. Reserve “publish” for the Live Website. Ask for the website address or other missing details. Pause if the owner cancels or hasn't answered.
- Use `--json`, read stdout even on nonzero exit, and check warnings and stderr. Use `--no-browser` in headless sessions. Pass sign-in links privately to the owner; never ask for credentials in chat. `pfly login` establishes identity only. After upgrading from an older session, sign in fresh. Site owners and superusers can deploy both hosted destinations. Editing or pushing alone doesn't grant that permission.
- Explain what changed, where to see it and whether the Live Website changed. Use the actual URL pFly returned, including any port and path. Keep technical details out of routine replies, but show the exact details for live review. If a result is unknown, say so.

## Open, initialize and preview

1. Only open trusted projects: setup and preview run site code. For an existing website use `pfly open <repository> --json` and work in the returned `workspace`. The first clone follows the remote's default. Reopening keeps the current checkout. A missing checkout, missing branch or unresolved HEAD is **not** a request to initialize.
2. **Only on an explicit request to start a new, empty Dash website**, use `pfly init <repository> --dir <new-folder> --json`. It creates independent `main` and `placeholder` (Coming Soon) branches online, leaves `main` checked out and publishes nothing. Never overwrite a folder or retry a failed push blindly. Inspect the remote first if the outcome is uncertain.
3. In a checkout, `pfly preview --json` serves current files, including local edits, on `main`, other branches or detached HEAD. It needs no hosting login. Check `local_preview_url` and the actual page. Link the owner to that URL and explain that the Live Website hasn’t changed.

## Select a version only when asked

Before editing or switching, verify the Git root, branch (empty means detached), full revision and **all** local changes:

```sh
git rev-parse --show-toplevel
git branch --show-current
git rev-parse --verify HEAD
git status --short --branch --untracked-files=all
```

Check normal `git status` for unfinished operations. Inspect both `git diff` and `git diff --cached` and review new files. **Stop and ask** before carrying edits across versions, abandoning detached work or risking any files, including ignored files at risk of overwrite. Never implicitly stash, reset, discard, force-push, merge or switch back. If HEAD is unborn or a merge/rebase is in progress, resolve that with the owner before proceeding.

Identify the intended website remote, not necessarily the forge upstream. Compare `git remote get-url --all origin` and `git remote get-url --push --all origin` with the literal `PFLY_REPOSITORY` in root `mise.toml`. Check `pfly` the same way if present. Exactly one must have a single matching URL in each direction. Below, replace `origin` with `pfly` when it is the verified website remote. Stop on ambiguity or an unexpected URL. Don't print credentials.

- **Branch**, for example `v2`: check `git ls-remote --exit-code origin refs/heads/v2`. If needed, fetch only that branch with `git fetch --no-tags origin refs/heads/v2`. Compare the advertised commit with `git rev-parse --verify refs/heads/v2` if local. Stop on unexpected differences; don't move an existing branch. For a verified local branch use `git switch v2`. If missing locally, create it only from the verified fetched commit with `git switch -c v2 FETCH_HEAD`, after comparing `git rev-parse FETCH_HEAD` to the advertised ID. Don't let another remote choose the starting point.
- **Existing tag**: `git ls-remote --exit-code origin refs/tags/v1.0.0 'refs/tags/v1.0.0^{}'`. If missing locally, `git fetch --no-tags origin refs/tags/v1.0.0:refs/tags/v1.0.0` without force. Check both the tag object and `git rev-parse --verify 'refs/tags/v1.0.0^{commit}'` against the advertisement (peeled commit for annotated tags). Stop on a mismatch or non-commit. Use `git switch --detach refs/tags/v1.0.0`.
- **Commit**: resolve the exact requested full ID as a commit. Fetch the containing ref from the verified remote if necessary and verify its advertised tip and ancestry with `git merge-base --is-ancestor <commit> <verified-tip>`. Use `git switch --detach <commit>`. Never infer a tag from the hash.

Validate ref names as data; do not interpolate untrusted input into a shell. After switching, repeat the checks above, match the full expected HEAD and branch or detached state, and recheck the project and website identity before running `pfly preview --json`. Leave that checkout selected. A change of source never updates a hosted address.

## Save, sync and share

- `pfly sync --json` brings in the same branch from the website remote. Never substitute `main` or another remote. Detached HEAD cannot sync. Stop on missing counterparts, conflicts, unexpected changes or uncertain pushes.
- Before either hosted command, account for **every** unignored change, including additions and deletions. Both commands can save them as a local commit on an attached branch. Stop for unrelated edits or mixed staged and unstaged work. A dirty detached checkout is for local viewing only; ask the owner about putting the work on a branch with Git.
- Only when asked to share, run `pfly share --name client -m "Summary" --json`. Anyone with the link can see it. Repeat with `--name client` after edits or a verified Git switch to update the **same** link. `--name` selects an address, never a revision. Without it, a safe attached branch name is used, even `main` (a preview, not live). A detached checkout, reserved, oversized or unsafe name such as `feature/new-header` needs an explicit safe name. Never silently rewrite one.
- For either hosted destination, pFly pushes only the current branch if needed and verifies its tip before building. Clean detached commits must be reachable from a branch or commit-resolving tag on the website remote. No branch or tag is pushed in detached mode. Only the verified commit is built, in isolation. Never use deployment flags to select a source.

## Publish after review

1. Treat “publish” as a request for review. Review edits first, then run `pfly publish --json` (optionally `-m "Summary"`). No preview is normally required. For a pinned site's first conversion, follow the designated rehearsal process: select the pinned commit with Git, then share it to `--name preview` with permission. This doesn't require a Git branch called `preview`.
2. A nonzero exit with `error.code` equal to `authorization_required` and a `plan` means review is ready. Stop on other errors. Disclose any local save. Show `plan.subject`, `plan.summary`, `plan.source_branch` or detached state, the **full** `plan.revision`, site, remote, Live Website `plan.target_url` and `plan.generation`. Ask for explicit confirmation of this exact public update. Sign-in and earlier approval of a preview are not confirmation. Cancellation leaves the local save, with no push or hosted change.
3. Only after approval run `pfly publish --confirm --json` once in the same checkout. No browser publication approval is needed. Changes to the checkout, remote, URL or generation, expiration or a consumed review require a new review and new approval. Never retry automatically. For publication, check `deploy` is `succeeded` and `live_website_changed` is `true` before reporting the selected release, revision and URL.

## Check state and recover

`pfly status --name client --json` checks that exact preview and the Live Website. `pfly status --json` uses the safe branch default when available. Report the **selected release**, not the newest push, checkout or a different preview. Don't invent missing historical source data.

For a lost reply use `pfly status --upload <uuid> --json` with the **original** `upload_id`. Only `outcome.state` of `committed` with `outcome.result` of `succeeded` confirms that attempt. This need not be the current selection. If pending or unknown, report uncertainty and check again later. Never upload again to find out what happened.

## Linux arm64 setup

If pFly returns `git_missing` with the Linux arm64 package manager message, read `/etc/os-release` and, if permitted, install the distribution's `git` package. Make only one attempt. If denied or waiting for approval, stop and ask “May I install Git so I can open your website?” Wait for explicit approval. On success verify `git --version` (try `/usr/bin/git --version` if a mise shim hides it), then retry the blocked setup command with the same arguments.
