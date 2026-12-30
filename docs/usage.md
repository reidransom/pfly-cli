---
layout: default
title: Usage
description: Open or start a website, preview your edits, reuse a review link and publish the version you choose.
---

## Open your website

Open only projects you trust: setup and preview run website code on your computer. From your projects folder, use the repository address your developer gave you:

```sh
pfly open https://r2ware.dev/git/acme.git
cd acme
```

The first download opens the repository's default version in **Local Preview**. Reopening the same folder keeps the version and edits already there. Opening never creates starter pages or changes what visitors see.

Want to change versions? Ask your [agent](#ai-agents) to do it for you. Developers can [select a version with Git](#choose-the-source-with-git). pFly always works with the version in the folder, including `main`.

### Start a new website

Only if your developer has set up an **empty Dash repository** and you want starter pages, use this instead of opening an existing website:

```sh
pfly init https://r2ware.dev/git/acme.git --dir acme
cd acme
pfly preview
```

Choose a new folder. Initialization saves two independent versions online: the website starter (`main`) and Coming Soon (`placeholder`). It leaves you on `main`. Nothing is shared or published. Ask your agent to show Coming Soon when you want to see it. If another writer has already started the site, open it instead. A missing folder or unavailable remote is not proof the website is empty.

The server must support checking that the repository is still empty when it saves both versions together. If pFly cannot verify support, check your Git access and ask your administrator to check the server. It won't try an ordinary push instead.

If the connection drops or pFly cannot confirm the result, **don't retry blindly**. Inspect `git ls-remote --refs https://r2ware.dev/git/acme.git` (using your own URL). If both starters were saved, use `pfly open` in a new folder. If you see other work, check with its author. Only initialize again after confirming that the repository is still empty.

### Sign in to Dash

Sign in when prompted or run `pfly login`. Use `pfly login --origin https://team.r2ware.dev:8443` for a custom service address. Sign in fresh after upgrading from an older session. There is **one sign-in**, with no choice of access level. It identifies you; it doesn't approve a publication.

An active site owner or superuser can update both Shared Previews and the Live Website. Access to edit or save source alone doesn't grant either permission. An existing checkout can still run Local Preview while you're signed out. Run `pfly logout` to sign out. Keep sign-in codes and links private.

### Sign in to Dash on Linux

Run `pfly login` from your usual user session. Approve sign-in in your browser. The credential helper stores the session in an unlocked default Secret Service keyring, such as GNOME Keyring, on your user session D-Bus. pFly keeps account details such as name and email, not tokens, in `${XDG_STATE_HOME:-$HOME/.local/state}/pfly/auth.json`.

Over SSH, run `pfly login --headless`. Open the printed link on another device and enter the code if prompted while the command is running. Headless mode still needs an active user session bus and unlocked default keyring. If you see `OS keyring operation failed`, check both, then sign in again. Run later commands as that user. There is no credential-file fallback. Contact your administrator to revoke access if a machine is lost.

### Git on Linux arm64

pFly reuses installed Git on Linux arm64. If setup reports `git_missing`, install the `git` package using your distribution's package manager (for example, `sudo apt install git` on Debian or Ubuntu). pFly doesn't run the package manager. Verify `git --version`, then retry setup. If a mise shim hides the package, check `/usr/bin/git --version` directly.

## Edit and preview

Save edits in your editor. Reopen the current version any time with:

```sh
pfly preview
```

Local Preview includes your edits, even if you haven't saved a revision. Neither opening nor previewing changes versions or brings in updates from elsewhere.

## Share a preview

Choose a name for the review link. Check **all** edits first: sharing saves all unignored changes, including added and deleted files, as a revision if needed. Don't include unrelated work. Anyone with the link can see the Shared Preview unless access is restricted.

```sh
pfly share --name client -m "Update the homepage headline"
```

The first share creates the preview. Send the link pFly returns. Retrieve it later with `pfly status --name client`. To update it, edit the site and run `pfly share --name client` again. Ask your agent to open `v2` and repeat to show the redesign at the **same URL**. For example, the link could be `https://client.acme.r2ware.app` throughout. The name selects an address, never a version. Other links and your Live Website stay as they were.

Without a name, `pfly share` uses the current branch name when safe. Sharing `main` this way creates a **preview**, such as `https://main.acme.r2ware.app`, not the Live Website. `v2` has its own preview too. If the branch has a slash (`feature/new-header`), the name is reserved or too long, or you're viewing an older revision without a branch, supply a short explicit name such as `client`. A conflicting or disabled address cannot be reused.

When Dash selects the first release for a preview, pFly waits up to 30 seconds (within `--timeout`) to verify HTTPS before reporting the link ready. A protected preview can show a sign-in prompt. Later updates reuse the link without checking HTTPS again.

If pFly reports that the release was selected but HTTPS couldn't be verified, **don't share again to check**. Keep the returned URL and upload ID. Run `pfly status --upload <id>` to inspect that deployment and `pfly status --name client` to check the current selection. Both are read-only. Try the same link in your browser before sending it. In JSON, this nonzero exit has `error.code: "https_not_ready"`, `deploy: "succeeded"` and `https_ready: false`. A verified first link has `https_ready: true`; updates omit the field.

## Sync with another editor

```sh
pfly sync
```

Start with a clean folder. Sync brings in changes from the same branch on the website remote, not from `main` or a separate forge. If that branch is missing or there's a conflict, stop and resolve it with your collaborator. Sync can't run without a current branch. Review the result in Local Preview. Syncing doesn't deploy.

## Check status

```sh
pfly status
pfly status --name client
```

The first command shows local work and the selected builds for the Live Website and the default preview, if available. The second asks for exactly `client`, never another enabled preview. A lookup doesn't create a preview. Read the release and source reported for the address, not the newest push or what's in your folder. Older releases may lack source information.

Check warnings, including when offline or signed out. An unavailable result is unknown. Status doesn't sign in, install tools or deploy. Use `pfly login` separately if needed. For a particular attempt, [inspect its upload](#if-publishing-stops-partway).

## Publish your website

You can publish Coming Soon, the full site or another version independently. You don't have to share first on a normal site. Check **every** edit before starting: pFly may save unignored edits as a local revision before showing the review.

### Publish from a terminal

```sh
pfly publish -m "Open registration for spring classes"
```

1. Read the change summary, branch if present, exact revision, website, remote, Live Website URL and generation. The generation identifies the version of the destination you're replacing.
2. Confirm only the update you've reviewed. Decline or press Enter to cancel. A disclosed local save remains, but cancelling doesn't push or update a hosted address.
3. After confirmation, pFly verifies the saved revision online, builds that revision separately and checks that the source and destination still match before selecting the new release. Keep the terminal open. There is no second approval in a browser.
4. Check the reported release and open the returned URL. A successful online save alone doesn't establish publication.

### Publish with JSON

For agents and scripts, request the review in the same folder:

```sh
pfly publish --json
```

A nonzero exit with `error.code` of `authorization_required` and a `plan` means a review is ready. If `commit_created` is `true`, tell the owner a revision was saved locally. Show the plan's `subject`, `summary`, `source_branch` (absent when detached), full `revision`, `site`, `remote`, `target_url` and `generation`. Stop on other errors. Only after the person confirms these exact details, run once:

```sh
pfly publish --confirm --json
```

A new review replaces the old one. A confirmation attempt consumes it. If the review expires, the checkout or destination changes, or you see `approval_stale`, prepare and confirm a fresh review. Don't reuse the previous answer. For a live update check that `deploy` is `succeeded` and `live_website_changed` is `true`. Read the selected `release_id`, `source` and `url`, not just `push`.

### If publishing stops partway

If a share or publication was interrupted, **don't deploy again to check**. Substitute the original `upload_id` below, even if you've since changed versions:

```sh
pfly status --upload 7ce8d243-dbad-4e16-85ba-4c0ff94527f9 --json
```

Only `outcome.state` of `committed` with `outcome.result` of `succeeded` confirms that attempt. A later release or rollback can change what's visible today. For a pending or unknown result, wait and inspect the same ID again. Provide the operator with any reported `upload_id`, `operation_id` and `manifest_id` if uncertainty persists. After a definite failure, correct the problem before starting another share or a fresh publication review. A failed build leaves the selected site intact.

## Environments

| Website | Who sees it | How it updates |
| --- | --- | --- |
| Local Preview | You, on your computer | Save edits; `pfly preview` to reopen |
| Shared Preview | Anyone with the link unless restricted | `pfly share --name client` for that link |
| Live Website | Your visitors | `pfly publish` and confirm |

## AI agents

### Ask your agent to edit your website

You can ask in your own words. You don't need to type Git commands.

| Ask your agent | What it does |
| --- | --- |
| “Show me the homepage on main.” | Checks your work, selects that version with Git if necessary and opens Local Preview |
| “Send the current version to the client.” | Shares to `client` and returns the actual link |
| “Switch to v2 and update that same link.” | Stops for unfinished work, verifies and selects `v2`, then shares to `client` again |
| “Show me the version tagged v1.0.0 locally.” | Verifies the existing tag and previews its exact saved revision without moving branches |
| “What’s live?” | Checks the selected release with `pfly status --json` |
| “Prepare this for publication.” | Presents the exact local review and waits for your answer |
| “I approve that revision at that live URL.” | Confirms the reviewed update once and reports the result |

### Install the pFly skill

Install the CLI and [Claude Code](https://code.claude.com/docs/en/setup) or [OpenCode V2](https://opencode.ai/docs/). The platform archives contain only the CLI. Get the matching [pFly source](https://github.com/reidransom/pfly-cli/releases) from a checkout or the **Source code** download. From that source tree, install the skill for your agent:

**Claude Code** ([skill discovery](https://code.claude.com/docs/en/skills#choose-where-skills-load)):

```sh
mkdir -p "$HOME/.claude/skills/pfly"
cp skills/pfly/SKILL.md "$HOME/.claude/skills/pfly/SKILL.md"
```

Start `claude` in your website folder. Use `/skills` to see it or `/pfly` to invoke it.

**OpenCode V2** ([skill discovery](https://opencode.ai/docs/skills#discovery)):

```sh
skill_dir="${XDG_CONFIG_HOME:-$HOME/.config}/opencode/skills/pfly"
mkdir -p "$skill_dir"
cp skills/pfly/SKILL.md "$skill_dir/SKILL.md"
```

Start `opencode` in the website folder. Include `@pfly` in your prompt to load it explicitly. OpenCode can also discover the Claude Code copy.

## Developer setup

### Keep Forgejo or GitHub as `origin`

For Dash, exactly one of `origin` and `pfly` must have one effective fetch URL and one effective push URL matching `PFLY_REPOSITORY` byte for byte. Check `git remote get-url --all origin` and `git remote get-url --push --all origin`, then the same for `pfly` if present. Reuse a match. Never overwrite or guess a remote. If `origin` is a forge and the name `pfly` is free:

```sh
git remote add pfly https://r2ware.dev/git/acme.git
git fetch --no-tags pfly
pfly doctor
```

Keep the default fetch mapping and existing forge upstreams. A missing or ambiguous match blocks managed hosting, not local preview. Without a repository declaration sync uses `origin`; an unreadable or invalid declaration must be corrected first.

### Choose the source with Git

The agent or developer, not pFly, chooses the checkout. Before **each** switch inspect the worktree, including new and deleted files, and check for interrupted operations:

```sh
git branch --show-current
git rev-parse --verify HEAD
git status --branch --untracked-files=all
git diff
git diff --cached
```

Stop before carrying or losing unfinished work. Don't auto-stash, discard, reset, force-push or switch back. In these examples `origin` is the verified website repository; substitute `pfly` if appropriate.

```sh
git ls-remote --exit-code origin refs/heads/v2
git rev-parse --verify refs/heads/v2
```

Compare the IDs before `git switch v2`. If the branch isn't local, fetch just that ref with `git fetch --no-tags origin refs/heads/v2`, verify `FETCH_HEAD` against the advertised ID, then use `git switch -c v2 FETCH_HEAD`. Stop on unexpected differences. Never use another remote's tracking branch as a substitute.

For a tag, compare the advertised tag object and peeled commit with the local tag. Fetch a missing tag without overwriting a different one:

```sh
git ls-remote --exit-code origin refs/tags/v1.0.0 'refs/tags/v1.0.0^{}'
git fetch --no-tags origin refs/tags/v1.0.0:refs/tags/v1.0.0
git rev-parse --verify refs/tags/v1.0.0
git rev-parse --verify 'refs/tags/v1.0.0^{commit}'
```

Once verified, use `git switch --detach refs/tags/v1.0.0`. For a particular commit verify its full ID and ancestry from the intended remote ref, then `git switch --detach <commit>`. Recheck the branch, full HEAD, status and repository settings after any switch. Run `pfly preview` only when they match expectations.

- **Attached:** a hosted update can save intended edits and push only the current branch if needed. Mixed staged and unstaged work needs attention first. pFly verifies the exact same-named tip before building. No other branch must be merged or advanced.
- **Detached:** Local Preview can include edits. To save work, first choose a branch with Git. A hosted update requires a clean commit reachable from a current website branch or commit-resolving tag, not just a local tag or forge ref. No ref is pushed. Share with a name; publish without one. No branch or tag is inferred from a commit.
- **Unverified:** stop on missing evidence, divergent history, a changed checkout, an unborn HEAD, unfinished operations or a failed or uncertain push. Never fall back to another ref.

### Website tasks

Commit a regular root `mise.toml` with literal `run` commands for each task. Discovery doesn't evaluate scripts, templates or inherited tasks. Keep workflow tasks independent. Choose one deployment contract. Both need `preview` to start or reuse a reachable server and `local-status` to inspect it without starting it. Return one small JSON object on stdout, such as `{"running":true,"url":"http://127.0.0.1:4000/"}` or `{"running":false}` for a stopped server. Send diagnostics to stderr and exit nonzero on failure.

### Dash-managed sites

Use the literal HTTPS repository URL under `[env]` on `r2ware.dev` or its subdomain, including any non-default port and `/git/<site>.git`. Omit credentials, queries and fragments. It's the only project-defined `PFLY_*` setting. Use `deploy-build` for the site build only, with no hosted operation:

```toml
[tools]
"github:reidransom/jigyll" = { version = "1.19.0", matching = "jigyll" }

[env]
PFLY_REPOSITORY = "https://r2ware.dev/git/acme.git"

[tasks.preview]
run = "jigyll up --json"

[tasks.local-status]
run = "jigyll status --json"

[tasks.deploy-build]
run = "jigyll build -q >&2"
```

Put `project.toml` beside the site config in the build directory. For a nested site set a literal `dir = "docs"` on each task and put `project.toml` in `docs/`. Use the same service origin and slug:

```toml
[takeoff.default]
url = "https://r2ware.dev"
site = "acme"
directory = "./_site"
cdn_prefixes = []
```

Ignore generated files in Git. Exclude `mise.toml`, `mise.lock`, `project.toml`, local configuration, scripts and unrelated files from the generator's **published output**. Inspect the result, not just ignore rules. For revisioned assets, use the prepared public `PFLY_CDN_URL` in the build and set `cdn_prefixes` to match the asset directory.

### Takeoff integration

Install a compatible trusted Takeoff executable outside the checkout, for example in `~/.local/bin`. pFly reads the committed site configuration and calls Takeoff directly to prepare, upload, finalize or inspect an upload. Its destination key is a hosting address, **not** the source branch. The public `main` preview and the live destination use different keys. Don't define credentialed transfer or status tasks in the project.

After remote proof, pFly builds the pinned revision and its settings in an isolated tree, without unrelated files or stale output. It records the commit and any attached branch against the upload, then rechecks source and destination before finalization. This evidence describes the build; it doesn't grant access. Dash checks current publication permission. Authorized standalone Takeoff deployments remain separate and don't require a Git checkout.

### Credential boundaries

The helper manages sign-in and refresh. Git and hosting credentials are separate. pFly uses short-lived hosting access for trusted Dash requests. Only the verified Takeoff process receives that credential, through a minimal environment. No website task, build, command argument or saved review should contain it. Avoid dotenv imports, secret settings and tracing. Project code still runs as your user: this isn't a sandbox.

### Generic providers

Keep `origin` and the provider's own authentication. Use `pfly share` without a name on a non-main working branch; named previews are a Dash feature. Omit `PFLY_REPOSITORY` and managed phases. In addition to the local tasks, provide `remote-status` and `deploy`. Return the actual state of both destinations, for example:

```json
{
  "shared_preview": null,
  "live_website": {"branch":"main","url":"https://example.org","deployed":false,"state":"ready"}
}
```

Use the same fields for a present preview. The `deploy` task checks `PFLY_REVISION`, `PFLY_BRANCH`, `PFLY_ENVIRONMENT` and the live `PFLY_TARGET_URL` before deploying. Return the public URL, branch and environment, for example `{"url":"https://preview.example.org","branch":"preview","environment":"preview"}`. pFly provides no Dash credential to generic providers.

### Verify before enabling a site

Verify compatible versions of Dash and its schema, WalGit, `takeoffd`, the credential helper, pFly, Takeoff, mise and project tools. Check that no webhook or CI job deploys on push. An unverified trigger blocks enablement. Review everything sent on the first push, including history and files outside a nested site.

Run `pfly doctor` and `pfly status`. Doctor may prepare tools and start Local Preview. Check warnings, the selected remote and the configured live address before deployment. Don't use share, publication review or a transfer as a dry run. For a pinned conversion only, rehearse the designated commit on `pfly share --name preview` before the first live switch. This requires permission, not a Git branch named `preview`.
