package gitx

import (
	"context"
	"os"
	"strconv"
	"strings"

	"github.com/reidransom/pfly-cli/internal/execx"
)

// A detached checkout has no branch to push. Only the website's advertised
// heads and tags count, never local tags, tracking refs or another remote.
func (c Client) verifyReachable(ctx context.Context, dir string, expected Snapshot) error {
	c.env = execx.MergeEnv(c.env, "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_GRAFT_FILE="+os.DevNull)
	refs, err := c.execGit(ctx, dir, "ls-remote", "--refs", "--heads", "--tags", expected.Remote)
	if err != nil {
		return newError(CodeGitCommand, ErrGitCommand, "Cannot inspect website branches and tags. Check repository access.", "")
	}
	var tips, exclude strings.Builder
	for line := range strings.Lines(refs.Stdout) {
		oid, ref, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		if !validOID(oid) || !(strings.HasPrefix(ref, "refs/heads/") || strings.HasPrefix(ref, "refs/tags/")) {
			return newError(CodeGitCommand, ErrGitCommand, "Invalid website history response.", "")
		}
		tips.WriteString(oid + "\n")
		exclude.WriteString("^" + oid + "\n")
	}
	// A revision minus all advertised histories is empty iff it is reachable.
	// rev-list peels annotated tags and ignores tags of non-commit objects.
	proof := func() (execx.Result, error) {
		return c.runner.Run(ctx, execx.Spec{Name: c.gitPath, Dir: dir, Env: c.env,
			Args:  []string{"rev-list", "--max-count=1", expected.Revision, "--stdin"},
			Stdin: strings.NewReader(exclude.String())})
	}
	result, err := proof()
	if err != nil {
		// A fresh tip need not exist locally. Fetch the advertised objects
		// into disposable storage, without changing refs, tags or FETCH_HEAD.
		if err := c.VerifyLocal(ctx, dir, expected); err != nil {
			return err
		}
		objects, err := c.runGit(ctx, dir, "rev-parse", "--path-format=absolute", "--git-path", "objects")
		if err != nil {
			return err
		}
		tmp, err := os.MkdirTemp("", "pfly-history-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		c.env = execx.MergeEnv(c.env, "GIT_OBJECT_DIRECTORY="+tmp,
			"GIT_ALTERNATE_OBJECT_DIRECTORIES="+strconv.Quote(strings.TrimSuffix(objects.Stdout, "\n")))
		_, err = c.runner.Run(ctx, execx.Spec{Name: c.gitPath, Dir: dir, Env: c.env,
			Args: []string{"-c", "remote." + expected.Remote + ".mirror=false", "fetch", "--no-tags", "--no-prune",
				"--no-write-fetch-head", "--no-auto-maintenance", "--no-recurse-submodules", "--refmap=", "--stdin", expected.Remote},
			Stdin: strings.NewReader(tips.String())})
		if err != nil {
			return newError(CodeGitCommand, ErrGitCommand, "Cannot fetch the website history needed to verify this commit.", "")
		}
		result, err = proof()
		if err != nil {
			return newError(CodeGitCommand, ErrGitCommand, "Cannot verify this commit in website history.", "")
		}
	}
	if result.Stdout != "" {
		return newError(CodeUnreachableCommit, ErrUnreachableCommit, "Use Git to check out a commit reachable from a website branch or tag.", "")
	}
	return nil
}
