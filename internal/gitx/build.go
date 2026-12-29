package gitx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/reidransom/pfly-cli/internal/execx"
)

// WithBuildTree materializes the pinned tree without registering a worktree,
// sharing the user's index or running checkout hooks. The caller validates
// the project contract in root and builds there before returning.
func (c Client) WithBuildTree(ctx context.Context, dir string, expected Snapshot, build func(root string) error) (err error) {
	if err := c.VerifyLocal(ctx, dir, expected); err != nil {
		return err
	}
	base, err := os.MkdirTemp("", "pfly-build-*")
	if err != nil {
		return err
	}
	defer func() {
		if cleanup := os.RemoveAll(base); cleanup != nil {
			err = errors.Join(err, cleanup)
		}
	}()
	root := filepath.Join(base, "site")
	if err := os.Mkdir(root, 0700); err != nil {
		return err
	}
	objects, err := c.runGit(ctx, dir, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return err
	}
	// Use only committed files, even for sparse checkouts and export-ignore.
	// Keep the private Git metadata outside the build root. Never populate
	// the user's object store or honor their checkout filters and hooks.
	gitDir := filepath.Join(base, "git")
	isolated := c
	path, _ := execx.EnvValue(c.env, "PATH")
	isolated.env = []string{"PATH=" + path, "GIT_DIR=" + gitDir, "GIT_WORK_TREE=" + root,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
	format := "sha1"
	if len(expected.Revision) == 64 {
		format = "sha256"
	}
	if _, err := isolated.runGit(ctx, root, "init", "--quiet", "--template=", "--object-format="+format); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(gitDir, "info"), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(gitDir, "info", "attributes"), []byte("* -text -filter -ident -working-tree-encoding\n"), 0600); err != nil {
		return err
	}
	isolated.env = append(isolated.env, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+strconv.Quote(strings.TrimSuffix(objects.Stdout, "\n")))
	if _, err := isolated.runGit(ctx, root, "read-tree", expected.Revision); err != nil {
		return err
	}
	if _, err := isolated.runGit(ctx, root, "checkout-index", "--all"); err != nil {
		return err
	}
	if err := c.VerifyLocal(ctx, dir, expected); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return build(root)
}
