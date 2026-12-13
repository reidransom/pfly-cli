package gitx

import (
	"context"
	"path/filepath"
	"strings"
)

// WorktreeGitDir resolves the metadata directory for this checkout, including
// linked worktrees whose .git entry is a file.
func (c *Client) WorktreeGitDir(ctx context.Context, dir string) (string, error) {
	res, err := c.runGit(ctx, dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	path := strings.TrimSuffix(res.Stdout, "\n")
	if !filepath.IsAbs(path) {
		return "", newError(CodeGitCommand, ErrGitCommand, "Could not locate the workspace metadata.", "")
	}
	return path, nil
}
