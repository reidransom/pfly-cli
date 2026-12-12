---
layout: guide
title: The pFly workflow
description: Start with a repository link. Edit your website on your computer, share a preview for feedback, and publish the revision you approve.
---

## Open your website

With pFly installed, open a terminal in the folder where you keep your projects.
Replace the example URL with the link from your developer.

```
pfly open https://r2ware.dev/git/acme.git
```

For a Dash site, pFly asks you to sign in if needed. Choose **preview access**
to edit and share. You can approve a single live update later with the same
account. To sign in ahead of time, run `pfly login`.

pFly downloads the site, prepares its tools, creates or reuses a working
version, and opens **Local Preview** in your browser. Switch to the website
folder for the rest of this guide. For the example above, run `cd acme`.

## Edit and preview

Open the website folder in your editor. Try changing the homepage headline,
save the file, then check it in Local Preview. Only you can see these edits
on your computer. Use this command to reopen the preview.

```
pfly preview
```

## Share a preview

When the headline is ready for feedback, check all your edits. Sharing saves
**all changes** in the website folder, including new files and deletions.
Files your project ignores are skipped.

```
pfly share -m "Update the homepage headline"
```

Send the **Shared Preview** URL to your reviewers. On Dash, the first share
from the default working version creates the preview if needed. Run
`pfly share` again after edits to update the same link. Visitors to the
Live Website still see the previous release.

## Sync with another editor

If a teammate shared changes, save any local edits as a revision first.
Once your working version is clean, bring in the latest updates.

```
pfly sync
```

pFly brings in your teammate’s shared edits, then any changes from the live
branch. Review the result in Local Preview. If the edits conflict, pFly lists
the affected files and tells you which updates succeeded. Resolve the
conflict with your teammate before sharing again.

## Check status

```
pfly status
```

Check for local edits, find the preview and live URLs, and see which versions
are deployed. Status also shows your last known sign-in permissions and how
far ahead or behind your working version is.

The comparison uses the last revisions your computer saw. If you’re offline,
pFly shows the information it can verify and flags unavailable checks. Run
`pfly sync` when you’re ready to bring in online changes.

## Publish your website

**Run `pfly publish` in your website folder and confirm with `y` to deploy
the reviewed revision to the public site.** In an interactive terminal, the
same command handles approval and deployment. If you’re using an agent or
a script, see [Publish with JSON](#publish-with-json).

### Publish from a terminal

Run `pfly status` from your working version (usually `preview`). If you just
shared your changes and the saved revision looks right, you’re ready. If you
have unsaved changes, review them and run `pfly share` to save them and
update the preview, or commit them locally. Sharing is optional.

```
pfly publish
```

1. Check the revision message, full commit SHA, and **Live Website** address. The SHA identifies the exact version you’re about to publish. If pFly asks you to sync, run `pfly sync`, review the combined changes, and run `pfly publish` again.
2. At `Publish this revision to the Live Website? [y/N]`, type **`y` and press Enter**. Pressing Enter alone cancels.
3. If you have preview access on Dash, approve the update in your browser or follow the printed link on another device. With publish access, pFly continues immediately after your terminal confirmation.
4. **Keep the terminal open.** pFly updates `main` to the approved revision and runs the website’s `deploy` task to build, upload, and activate the release. It then returns you to your working version.

Wait for **“Your Live Website has been published.”** Open the URL printed
below that message and check your changes on the public page.

### Publish with JSON

An agent can handle the SHA for you. To review what will go live, ask
pFly for the current revision and destination.

```
pfly publish --json
```

The review command returns `authorization_required` with a nonzero exit
status. Check the message in `plan.subject` and the live URL in
`plan.target_url`. Keep the full commit SHA from `plan.revision` with that
review. If you already have the approved SHA and know the destination,
you can go straight to the deployment command.

**After explicit approval, deploy the reviewed commit.** Replace
`FULL_COMMIT_SHA` with the exact SHA you reviewed.

```
pfly publish --confirm "FULL_COMMIT_SHA" --json
```

pFly checks that the working version still matches that SHA. A short SHA
or a branch name won’t work. The SHA identifies the commit only. Each run
reads the current live address and the latest `main` revision, then checks
both again after approval. If you change sites or hosting settings between
commands, review the destination again.

Complete any Dash browser approval and wait for the command to finish.
Check for `"deploy": "succeeded"` and `"live_website_changed": true`.
Open the returned `url` to verify the release. If you get `approval_stale`,
request a new plan and review it before confirming again.

### If publishing stops partway

“Saved your changes online” confirms the Git push. The live site can still
be serving the previous release. Run `pfly status` and check the live URL.
If deployment failed, repeat the publish steps with fresh approval. pFly
can deploy the same revision without another commit or push.

If deployment succeeded but pFly couldn’t return to your working version,
follow the workspace recovery instructions. The release is already live.

## Environments

| Website | Who sees it | How it updates |
| --- | --- | --- |
| Local Preview | You, on your computer | Save edits and check `pfly preview` |
| Shared Preview | Reviewers with the link | Run `pfly share` |
| Live Website | Your visitors | Run `pfly publish`, confirm, and wait for the live URL |

## AI agents

Open the website folder with your coding agent. Tell it where you want the
changes to appear and when to stop for review.

> Change the homepage headline to “Spring classes are open.” Show me the
> result locally and wait for my feedback.

| Ask your agent | What the agent does |
| --- | --- |
| “Show me my changes.” | Runs `pfly preview` |
| “Give me a link for the team.” | Runs `pfly share` and returns the URL |
| “Bring in Sarah’s edits.” | Runs `pfly sync` |
| “What’s live?” | Reads `pfly status --json` |
| “Prepare this for publication.” | Runs `pfly publish --json` and shows you the plan |
| “I approve this revision for that live URL. Publish it now.” | Passes the reviewed SHA to `pfly publish --confirm <commit-sha> --json`, checks the result, and returns the live URL |

All commands support `--json`. The agent must show you the revision and
destination and get your explicit approval before it runs the
[deployment command](#publish-with-json). It should keep the SHA from
that review so a later edit can’t silently replace the approved version.

## Developer setup

Commit the website and a root `mise.toml` with four tasks. The `preview`
task starts Local Preview, `local-status` and `remote-status` report what’s
running, and `deploy` publishes to the target for the current branch.
Configure the live hosting target for `main` before the first publication.
The `remote-status` task must return its public URL even before the first
release. On `main`, the `deploy` task must build and activate the site and
return the live URL, branch, and environment as JSON.

Push the website to `main` on `origin`, then run this check from the repository.

```
pfly doctor
```

Doctor verifies that the remote has `main`, prepares the project tools,
checks the four tasks, and may start Local Preview. It never deploys.
Once the checks pass, give the owner the repository URL. On Dash, the owner
can start with preview access and create the Shared Preview on first share
without configuring an API token.
