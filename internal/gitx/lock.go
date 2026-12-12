package gitx

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// LockWriter holds a non-blocking advisory lock shared by all worktrees.
// Close the returned file to release it. Never unlink it, since waiting
// processes could then hold locks on different inodes.
func (c *Client) LockWriter(ctx context.Context, dir string) (*os.File, error) {
	res, err := c.runGit(ctx, dir, "rev-parse", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	common := strings.TrimSuffix(res.Stdout, "\n")
	if !filepath.IsAbs(common) {
		common = filepath.Join(dir, common)
	}
	f, err := os.OpenFile(filepath.Join(common, "pfly.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, wrapError(CodeGitCommand, ErrGitCommand, err, "Cannot open the workspace lock.", "")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if err == syscall.EWOULDBLOCK {
			return nil, newError(CodeWorkspaceBusy, ErrWorkspaceBusy, "Another pFly operation is using this repository. Try again when it finishes.", "")
		}
		return nil, wrapError(CodeGitCommand, ErrGitCommand, err, "Cannot lock the workspace.", "")
	}
	return f, nil
}

// CheckMainAvailable must be called while on the working branch before
// switching to main or restoring a previous main ref.
func (c *Client) CheckMainAvailable(ctx context.Context, dir string) error {
	res, err := c.runGit(ctx, dir, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return err
	}
	for record := range strings.SplitSeq(res.Stdout, "\x00") {
		if record == "branch refs/heads/main" {
			return newError(CodeWorkspaceBusy, ErrWorkspaceBusy, "Another workspace is using main.", "")
		}
	}
	return nil
}
