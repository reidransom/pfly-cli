package gitx

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
)

const CodeIdentityMissing = "identity_missing"

var ErrIdentityMissing = errors.New("missing author or committer identity")

// SaveWorkingVersion stages the whole working version and makes at most one
// commit. The caller holds the writer lock and has prepared the deploy task.
func (c *Client) SaveWorkingVersion(ctx context.Context, dir string, start Snapshot, message string) (Snapshot, bool, error) {
	if err := start.RequireWorkingBranch(false); err != nil {
		return start, false, err
	}
	if _, err := c.VerifyDestination(ctx, dir, start); err != nil {
		return start, false, err
	}
	// Check the advertised default before staging, even when the cached remote HEAD is stale.
	if _, err := c.remoteHeads(ctx, dir, start.Remote, start.Branch); err != nil {
		return start, false, err
	}
	current, err := c.checkWorkspace(ctx, dir, start, false)
	if err != nil || !current.Dirty {
		return current, false, err
	}
	for _, ident := range []string{"GIT_AUTHOR_IDENT", "GIT_COMMITTER_IDENT"} {
		res, err := c.execGit(ctx, dir, "-c", "user.useConfigOnly=true", "var", ident)
		if err != nil || strings.Contains(res.Stdout, "<>") {
			return current, false, newError(CodeIdentityMissing, ErrIdentityMissing,
				"Run pfly login or ask the developer to configure your name and email.", "")
		}
	}
	if _, err := c.runGit(ctx, dir, "add", "-A"); err != nil {
		return current, false, err
	}
	// A staged edit and its unstaged reversal can cancel each other out.
	diff, err := c.execGit(ctx, dir, "diff", "--cached", "--quiet", "--no-ext-diff", start.Revision, "--")
	if err != nil && diff.ExitCode != 1 {
		return current, false, classifyGitError("check saved changes", diff, err)
	}
	current, err = c.checkWorkspace(ctx, dir, start, diff.ExitCode == 0)
	if err != nil || diff.ExitCode == 0 {
		return current, false, err
	}

	_, commitErr := c.runGit(ctx, dir, "commit", "-m", message)
	// A hook may edit files or fail, or cancellation may arrive after HEAD
	// advanced. Inspect the actual revision without undoing anyone's changes.
	check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	saved, err := c.resnapshot(check, dir, start)
	if err != nil {
		return current, false, err
	}
	if saved.Branch != start.Branch {
		return saved, false, workspaceChanged()
	}
	if saved.Revision == start.Revision && commitErr != nil {
		return saved, false, commitErr
	}
	parents, err := c.runGit(check, dir, "rev-list", "--parents", "-1", saved.Revision, "--")
	if err != nil || strings.TrimSpace(parents.Stdout) != saved.Revision+" "+start.Revision {
		return saved, false, workspaceChanged()
	}
	if commitErr != nil {
		return saved, true, commitErr
	}
	if !saved.sameRemote(start) {
		return saved, true, workspaceChanged()
	}
	if _, err := c.VerifyDestination(check, dir, start); err != nil {
		return saved, true, err
	}
	return saved, true, saved.RequireWorkingBranch(true)
}

func workspaceChanged() error {
	return newError(CodeWorkspaceChanged, ErrWorkspaceChanged, "The workspace changed. Review your working version before continuing.", "")
}

func (c *Client) checkWorkspace(ctx context.Context, dir string, expected Snapshot, clean bool) (Snapshot, error) {
	current, err := c.resnapshot(ctx, dir, expected)
	if err != nil {
		return expected, err
	}
	if !current.sameRemote(expected) || current.gitDir != expected.gitDir ||
		current.Branch != expected.Branch || current.Revision != expected.Revision {
		return current, workspaceChanged()
	}
	if err := current.RequireCheckout(clean); err != nil {
		return current, err
	}
	_, err = c.VerifyDestination(ctx, dir, expected)
	return current, err
}

// VerifyLocal checks the clean checkout and effective URLs without consulting
// the remote, including when the checkout is a partial clone.
func (c Client) VerifyLocal(ctx context.Context, dir string, expected Snapshot) error {
	if err := expected.RequireCheckout(true); err != nil {
		return err
	}
	c.env = execx.MergeEnv(c.env, "GIT_NO_LAZY_FETCH=1")
	_, err := c.checkWorkspace(ctx, dir, expected, true)
	return err
}

// VerifyDeploy checks the exact checkout before contacting the remote and again
// after the fresh tip lookup, in case it changed while waiting.
func (c *Client) VerifyDeploy(ctx context.Context, dir string, expected Snapshot) error {
	if err := c.VerifyLocal(ctx, dir, expected); err != nil {
		return err
	}
	heads, err := c.remoteHeads(ctx, dir, expected.Remote, expected.Branch)
	if err != nil {
		return err
	}
	if heads.Working != expected.Revision {
		return newError(CodeSyncRequired, ErrSyncRequired, "The online revision changed. Sync and review your website again.", "")
	}
	return c.VerifyLocal(ctx, dir, expected)
}
