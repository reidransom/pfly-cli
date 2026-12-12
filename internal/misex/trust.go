package misex

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
)

// CheckStatusTrust checks existing trust without invoking a task. mise run
// can automatically trust even a config that only contains simple tasks.
func (c *Client) CheckStatusTrust(ctx context.Context, root string, timeout time.Duration) error {
	config, err := c.CheckRootMiseTOML(root)
	if err != nil {
		return err
	}
	ctx, cancel := withOptionalTimeout(ctx, timeout)
	defer cancel()
	res, err := c.execMise(ctx, root, "trust", "--show")
	if err != nil {
		return newError(CodeMiseTrustFailed, ErrMiseTrustFailed, "Could not verify website configuration trust.", "")
	}

	// Normal mode lists directories. Paranoid mode lists individual files.
	// Refuse any untrusted parent as run could grant it trust as well.
	home, _ := execx.EnvValue(c.env, "HOME")
	trusted := false
	for line := range strings.Lines(res.Stdout) {
		path, ok := strings.CutSuffix(strings.TrimSuffix(line, "\n"), ": trusted")
		if !ok {
			trusted = false
			break
		}
		if strings.HasPrefix(path, "~/") && home != "" {
			path = filepath.Join(home, path[2:])
		}
		if path == root || path == config {
			trusted = true
		}
	}
	if !trusted {
		return newError(CodeMiseTrustFailed, ErrMiseTrustFailed, "The website configuration is not trusted.", "")
	}
	return nil
}
