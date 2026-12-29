package gitx

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/reidransom/pfly-cli/internal/execx"
)

type initRaceRunner struct {
	execx.Runner
	beforePush func()
}

func (r initRaceRunner) Run(ctx context.Context, spec execx.Spec) (execx.Result, error) {
	if slices.Contains(spec.Args, "push") {
		r.beforePush()
	}
	return r.Runner.Run(ctx, spec)
}

func TestInitWebsitePreservesOtherWriters(t *testing.T) {
	for _, tc := range []struct {
		name string
		ref  string
		race bool
	}{
		{"unresolved HEAD", "refs/heads/work", false},
		{"tag only", "refs/tags/v1", false},
		{"concurrent main", "refs/heads/main", true},
		{"concurrent placeholder", "refs/heads/placeholder", true},
		{"concurrent unrelated", "refs/heads/work", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newTestGitEnv(t)
			dir := t.TempDir()
			bare, target := filepath.Join(dir, "site.git"), filepath.Join(dir, "site")
			g.runGit(dir, "init", "--bare", "--initial-branch=main", bare)
			g.runGit(dir, "init", "--initial-branch=work")
			oid := g.commitFile(dir, "page", "writer's content", "First import")
			write := func() { g.runGit(dir, "push", bare, "HEAD:"+tc.ref) }
			if tc.race {
				g.client.runner = initRaceRunner{g.client.runner, write}
			} else {
				write()
			}
			if err := g.client.InitWebsite(t.Context(), target, bare, map[string]string{"page": "main"}, map[string]string{"page": "soon"}); err == nil {
				t.Fatal("initialized a nonempty remote")
			}
			if got := g.runGit(bare, "show-ref"); got != oid+" "+tc.ref {
				t.Fatalf("changed writer's refs: %s", got)
			}
			if _, err := os.Lstat(target); !os.IsNotExist(err) {
				t.Fatal("left a partial local checkout")
			}
		})
	}
}

func TestInitWebsiteRequiresDiscoveryAndAtomicSupport(t *testing.T) {
	g := newTestGitEnv(t)
	dir := t.TempDir()
	bare, target := filepath.Join(dir, "site.git"), filepath.Join(dir, "site")
	initialize := func() error {
		return g.client.InitWebsite(t.Context(), target, bare, map[string]string{"page": "main"}, map[string]string{"page": "soon"})
	}
	if err := initialize(); err == nil {
		t.Fatal("accepted unavailable remote")
	}
	g.runGit(dir, "init", "--bare", "--initial-branch=main", bare)
	g.runGit(bare, "config", "receive.advertiseAtomic", "false")
	if err := initialize(); err == nil {
		t.Fatal("accepted non-atomic push")
	}
	if got := g.runGit(bare, "for-each-ref"); got != "" {
		t.Fatalf("partial initialization: %s", got)
	}
}
