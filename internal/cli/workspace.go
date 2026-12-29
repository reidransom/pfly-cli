package cli

import (
	"context"
	"net/http"
	"os"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

type lockedWorkspace struct {
	*os.File
	root        string
	git         *gitx.Client
	mise        *misex.Client // nil if unavailable
	env         []string
	manager     *auth.Manager
	transport   http.RoundTripper
	contract    misex.Contract
	remote      string
	destination string
}

// lockWorkspace resolves the caller's directory and holds the repository-wide
// writer lock until Close. Check the branch and revision under this lock.
func (a *App) lockWorkspace(ctx context.Context, dir string) (*lockedWorkspace, error) {
	start, err := a.resolveDir(dir)
	if err != nil {
		return nil, WrapError("workspace_error", "Could not determine the website folder.", err)
	}
	bs := a.newBootstrapper()
	tools := bs.ExistingTools(ctx)
	if tools.GitPath == "" {
		return nil, NewError("git_missing", "Run pfly open to prepare the workspace before continuing.")
	}
	env := bs.EffectiveEnv()
	if a.NoBrowser() || a.Printer.IsJSON() {
		env = execx.MergeEnv(env, "R2WARE_GIT_NO_BROWSER=1")
	}
	if a.Printer.IsJSON() {
		env = execx.MergeEnv(env, "GIT_TERMINAL_PROMPT=0")
	}
	g := gitx.New(gitx.Options{Runner: a.Runner, Printer: a.Printer, GitPath: tools.GitPath, Env: env})
	root, err := g.RepoRoot(ctx, start)
	if err != nil {
		return nil, translateError(err, gitx.CodeNotGitRepo, "This folder is not a website workspace.")
	}
	lock, err := g.LockWriter(ctx, root)
	if err != nil {
		return nil, translateError(err, gitx.CodeGitCommand, "Could not lock the website workspace.")
	}
	w := &lockedWorkspace{File: lock, root: root, git: g, env: env, transport: a.hostingTransport}
	w.manager = auth.New(auth.Options{Runner: a.Runner, Printer: a.Printer, GOOS: a.GOOS, Env: env})
	if tools.MisePath != "" {
		w.mise = misex.New(misex.Options{Runner: a.Runner, Printer: a.Printer, MisePath: tools.MisePath, Env: env})
	}
	return w, nil
}
