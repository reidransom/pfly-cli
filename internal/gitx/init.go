package gitx

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/reidransom/pfly-cli/internal/execx"
)

const initRemote = "pfly-init"

// Check Git's actual push destination and both advertised old IDs. Only
// the guarded receiver can exclude a competing write after ls-remote.
const initPrePush = `#!/bin/sh
set -eu
[ "$2" = "$(git remote get-url origin)/require-empty" ] || exit 1
[ "$2" = "$(git remote get-url --push --all pfly-init)" ] || exit 1
count=0
while read -r local_ref local_oid remote_ref old_oid; do
  case "$old_oid" in ''|*[!0]*) exit 1 ;; esac
  count=$((count + 1))
done
[ "$count" = 2 ] || exit 1
git ls-remote --exit-code origin >/dev/null && exit 1
[ "$?" = 2 ]
`

// InitWebsite builds two root commits privately, then installs a main checkout
// only after both branches are verified on the website. Never reuse a checkout.
func (c *Client) InitWebsite(ctx context.Context, dir, repository string, main, placeholder map[string]string) error {
	target, err := ParseRepoTarget(repository, DefaultOrigin)
	if err != nil || target.Kind != TargetKindHTTPS || repository != target.Origin+"/git/"+target.Slug+".git" {
		return newError(CodeInvalidRepoTarget, ErrInvalidRepoTarget, "Use a canonical HTTPS website repository.", "")
	}
	for _, key := range []string{"GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_NAMESPACE"} {
		if _, set := execx.EnvValue(c.env, key); set {
			return newError(CodeInvalidRepoTarget, ErrInvalidRepoTarget, "Unset "+key+" before initializing a new website.", "")
		}
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		return newError(CodeTargetNotEmpty, ErrTargetNotEmpty, "Choose a new folder for initialization. Existing folders are never replaced.", "")
	}
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(parent, ".pfly-init-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	stage := filepath.Join(tmp, "site")
	if _, err := c.runGit(ctx, tmp, "init", "--template=", "--initial-branch=main", stage); err != nil {
		return err
	}
	if _, err := c.runGit(ctx, stage, "remote", "add", DefaultRemote, repository); err != nil {
		return err
	}
	if dest, err := c.PushDestination(ctx, stage); err != nil || dest != repository {
		return newError(CodePushDestination, ErrPushDestination, "The effective website URL does not match the requested repository.", "")
	}
	refs, err := c.execGit(ctx, stage, "ls-remote", "--exit-code", DefaultRemote)
	if err == nil || refs.ExitCode != 2 || refs.Stdout != "" {
		return newError(CodeGitCommand, ErrGitCommand, "Could not verify an empty website repository. Check access and existing branches and tags before initializing.", "")
	}

	// A temporary named remote lets Git resolve insteadOf and pushInsteadOf
	// exactly as it will for the push, without changing origin.
	guarded := repository + "/require-empty"
	if _, err := c.runGit(ctx, stage, "remote", "add", initRemote, guarded); err != nil {
		return err
	}
	if dest, err := c.pushDestination(ctx, stage, initRemote); err != nil || dest != guarded {
		return newError(CodePushDestination, ErrPushDestination, "The initialization destination was changed by Git configuration.", "")
	}
	if !c.supportsGuardedInit(ctx, stage, guarded) {
		return newError(CodeGitCommand, ErrGitCommand, "Could not verify guarded initialization support. Check Git access and ask your administrator to verify server support.", "")
	}

	placeholderID, err := c.starterCommit(ctx, stage, "placeholder", placeholder)
	if err != nil {
		return err
	}
	mainID, err := c.starterCommit(ctx, stage, "main", main)
	if err != nil {
		return err
	}
	hook := filepath.Join(tmp, "pre-push")
	if err := os.WriteFile(hook, []byte(initPrePush), 0700); err != nil {
		return err
	}
	// Git silently skips a non-executable hook, including on a noexec mount.
	if err := unix.Access(hook, unix.X_OK); err != nil {
		return newError(CodeGitCommand, ErrGitCommand, "Choose a folder where Git can run its initialization safety check.", "")
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		return workspaceChanged()
	}
	if dest, err := c.PushDestination(ctx, stage); err != nil || dest != repository {
		return workspaceChanged()
	}
	if dest, err := c.pushDestination(ctx, stage, initRemote); err != nil || dest != guarded {
		return workspaceChanged()
	}
	// libcurl can replay a POST on a reused connection if the reply is
	// lost. Close discovery's HTTP/1.1 connection before the only write.
	httpConfig := "http." + guarded + "."
	if _, err := c.execGit(ctx, stage, "-c", "core.hooksPath="+tmp, "-c", "remote."+initRemote+".mirror=false",
		"-c", httpConfig+"followRedirects=false", "-c", httpConfig+"version=HTTP/1.1",
		"-c", httpConfig+"extraHeader=Connection: close",
		"push", "--atomic", "-o", "walgit.require-empty=1", "--no-follow-tags", "--recurse-submodules=no", initRemote,
		"refs/heads/main:refs/heads/main", "refs/heads/placeholder:refs/heads/placeholder"); err != nil {
		return newError(CodePushUnknown, ErrPushUnknown, "Could not confirm atomic initialization. Inspect the website repository before trying again.", "")
	}
	refs, err = c.execGit(ctx, stage, "ls-remote", "--refs", "--sort=refname", DefaultRemote)
	if err != nil || refs.Stdout != mainID+"\trefs/heads/main\n"+placeholderID+"\trefs/heads/placeholder\n" {
		return newError(CodePushUnknown, ErrPushUnknown, "Could not verify both new branches. Inspect the website repository before trying again.", "")
	}
	if _, err := c.runGit(ctx, stage, "remote", "remove", initRemote); err != nil {
		return err
	}
	for _, branch := range []string{"main", "placeholder"} {
		if _, err := c.runGit(ctx, stage, "update-ref", "refs/remotes/origin/"+branch, "refs/heads/"+branch); err != nil {
			return err
		}
		if _, err := c.runGit(ctx, stage, "branch", "--set-upstream-to=origin/"+branch, branch); err != nil {
			return err
		}
	}
	if err := os.Rename(stage, dir); err != nil {
		return wrapError(CodeTargetNotEmpty, ErrTargetNotEmpty, err, "The website was initialized online. Use pfly open with a new folder.", "")
	}
	return nil
}

// commit-tree with no parent keeps the starters independent. Stage the shared
// file set twice, leaving main's index and files in place for the owner.
func (c *Client) starterCommit(ctx context.Context, stage, branch string, files map[string]string) (string, error) {
	args := []string{"add", "--"}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(stage, name), []byte(body), 0644); err != nil {
			return "", err
		}
		args = append(args, name)
	}
	if _, err := c.runGit(ctx, stage, args...); err != nil {
		return "", err
	}
	tree, err := c.runGit(ctx, stage, "write-tree")
	if err != nil {
		return "", err
	}
	commit, err := c.runGit(ctx, stage, "commit-tree", strings.TrimSpace(tree.Stdout), "-m", "Initialize "+branch)
	if err != nil {
		return "", err
	}
	oid := strings.TrimSpace(commit.Stdout)
	_, err = c.runGit(ctx, stage, "update-ref", "refs/heads/"+branch, oid, "")
	return oid, err
}
