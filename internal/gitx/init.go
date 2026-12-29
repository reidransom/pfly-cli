package gitx

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/reidransom/pfly-cli/internal/execx"
)

// The push advertisement can differ from our initial discovery. Require two
// creations (not even an up-to-date ref) and check for other refs immediately
// before sending the pack. Atomic receive-pack then guards both old OIDs.
const initPrePush = `#!/bin/sh
set -eu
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
	if _, err := c.execGit(ctx, stage, "-c", "core.hooksPath="+tmp, "-c", "remote.origin.mirror=false",
		"push", "--atomic", "--no-follow-tags", "--recurse-submodules=no", "--set-upstream", DefaultRemote,
		"refs/heads/main:refs/heads/main", "refs/heads/placeholder:refs/heads/placeholder"); err != nil {
		return newError(CodePushUnknown, ErrPushUnknown, "Could not confirm atomic initialization. Inspect the website repository before trying again.", "")
	}
	refs, err = c.execGit(ctx, stage, "ls-remote", "--refs", "--sort=refname", DefaultRemote)
	if err != nil || refs.Stdout != mainID+"\trefs/heads/main\n"+placeholderID+"\trefs/heads/placeholder\n" {
		return newError(CodePushUnknown, ErrPushUnknown, "Could not verify both new branches. Inspect the website repository before trying again.", "")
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
