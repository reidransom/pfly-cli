package gitx

import (
	"context"
	"crypto/sha256"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/reidransom/pfly-cli/internal/execx"
)

// Porcelain v2 includes the index blob IDs but not the contents of untracked
// and modified files. Bind those bytes too, so e.g. a second edit to the same
// file while waiting for Git credentials cannot be silently committed.
func (s *Snapshot) observeChanges(dir, status string) error {
	h := sha256.New()
	io.WriteString(h, status)
	var staged, unstaged bool
	for row := range strings.SplitSeq(status, "\x00") {
		var path string
		switch {
		case strings.HasPrefix(row, "? "):
			path = row[2:]
		case strings.HasPrefix(row, "1 "):
			fields := strings.SplitN(row, " ", 9)
			if len(fields) != 9 || len(fields[1]) != 2 {
				return workspaceChanged()
			}
			staged = staged || fields[1][0] != '.'
			if fields[1][1] == '.' {
				continue
			}
			unstaged = true
			if fields[1][1] == 'D' {
				continue
			}
			path = fields[8]
		default:
			continue
		}
		unstaged = true
		name := filepath.Join(dir, path)
		info, err := os.Lstat(name)
		if err != nil {
			return workspaceChanged()
		}
		io.WriteString(h, info.Mode().String()+":"+strconv.FormatInt(info.Size(), 10)+":")
		switch {
		case info.Mode().IsRegular():
			f, err := os.Open(name)
			if err != nil {
				return workspaceChanged()
			}
			_, err = io.Copy(h, f)
			f.Close()
			if err != nil {
				return workspaceChanged()
			}
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(name)
			if err != nil {
				return workspaceChanged()
			}
			io.WriteString(h, target)
		default:
			s.unsupported = true
		}
	}
	s.mixed = staged && unstaged
	h.Sum(s.changes[:0])
	return nil
}

// CommitSummary returns the complete change list, never a truncated review.
func (c *Client) CommitSummary(ctx context.Context, dir, revision string) (string, error) {
	if !validOID(revision) {
		return "", workspaceChanged()
	}
	res, err := c.runner.Run(ctx, execx.Spec{Name: c.gitPath, Dir: dir, Env: c.env, CaptureLimit: 64 << 10,
		Args: []string{"--no-replace-objects", "-c", "core.quotePath=true", "show", "--format=", "--no-show-signature",
			"--name-status", "--diff-merges=first-parent", "--no-color", "--no-renames", "--no-ext-diff", "--no-textconv", revision, "--"}})
	if err != nil || res.StdoutTruncated {
		return "", newError(CodeGitCommand, ErrGitCommand, "Cannot show the complete list of changes for this commit.", "")
	}
	return strings.TrimSuffix(res.Stdout, "\n"), nil
}
