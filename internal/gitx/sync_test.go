package gitx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/reidransom/pfly-cli/internal/execx"
)

func TestSyncMatchingBranchOnly(t *testing.T) {
	for _, branch := range []string{"main", "placeholder", "v2", "feature/new-header", "(detached)"} {
		t.Run(branch, func(t *testing.T) {
			t.Parallel()
			g := newTestGitEnv(t)
			website := g.initBareRepo("site.git", "trunk", false)
			forge := g.initBareRepo("forge.git", "trunk", false)
			dir, other := g.snapshotDir(website), g.snapshotDir(website)
			g.runGit(dir, "remote", "rename", "origin", "pfly")
			g.runGit(dir, "remote", "add", "origin", forge)
			g.runGit(dir, "fetch", "origin")
			g.runGit(dir, "switch", "-c", branch)
			g.runGit(dir, "branch", "--set-upstream-to=origin/trunk")
			g.runGit(dir, "config", "merge.ff", "false")
			g.runGit(dir, "config", "core.editor", "false")
			base := g.runGit(dir, "rev-parse", "HEAD")
			g.runGit(other, "switch", "-c", branch)
			first := g.commitFile(other, "shared", "remote", "new branch")
			g.runGit(other, "push", "origin", branch)
			remote := "pfly/" + branch
			r, err := g.client.SyncRepository(t.Context(), dir, website)
			if err != nil || r.Before != base || r.After != first || !r.Changed || !slices.Equal(r.Integrated, []string{remote}) {
				t.Fatalf("first sync: %+v, %v", r, err)
			}
			local := g.commitFile(dir, "local", "local", "work")
			tip := g.commitFile(other, "shared", "shared", "online")
			g.runGit(other, "push", "origin", branch)
			if branch != "main" {
				g.commitFile(other, "live", "independent", "live")
				g.runGit(other, "push", "origin", "HEAD:main")
			}
			refs := g.runGit(website, "show-ref")
			r, err = g.client.SyncRepository(t.Context(), dir, website)
			if err != nil || r.Before != local || !r.Changed || !slices.Equal(r.Integrated, []string{remote}) {
				t.Fatalf("divergent tips: %+v, %v", r, err)
			}
			if parents := g.runGit(dir, "rev-parse", "HEAD^1", "HEAD^2"); parents != local+"\n"+tip {
				t.Fatalf("unexpected history: %s", parents)
			}
			replay, err := g.client.SyncRepository(t.Context(), dir, website)
			if err != nil || replay.Changed || replay.After != r.After || len(replay.Integrated) != 0 {
				t.Fatalf("unexpected replay: %+v, %v", replay, err)
			}
			if s := g.snapshot(dir); s.RequireWorkingBranch(true) != nil || s.Branch != branch || s.Revision != r.After ||
				g.runGit(dir, "rev-parse", "--abbrev-ref", "@{upstream}") != "origin/trunk" || refs != g.runGit(website, "show-ref") {
				t.Fatalf("unexpected state: %+v", s)
			}
		})
	}
}

func TestSyncRefusals(t *testing.T) {
	t.Parallel()
	g := newTestGitEnv(t)
	bare := g.initBareRepo("site.git", "main", true)
	dir := g.snapshotDir(bare)
	g.runGit(dir, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing"))
	check := func(want error) {
		t.Helper()
		if r, err := g.client.Sync(t.Context(), dir); !errors.Is(err, want) || r.Changed {
			t.Fatalf("want %v, got %+v, %v", want, r, err)
		}
	}
	g.runGit(dir, "switch", "main")
	check(ErrGitCommand)
	g.runGit(dir, "switch", "--detach")
	check(ErrDetachedHead)
	g.runGit(dir, "switch", "preview")
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	check(ErrDirtyWorktree)
	g.runGit(dir, "commit", "-am", "local")
	if _, err := g.client.execGit(t.Context(), dir, "merge", "origin/preview"); err == nil {
		t.Fatal("expected conflict")
	}
	check(ErrOperationInProgress)
	g.runGit(dir, "merge", "--abort")
	g.runGit(dir, "remote", "set-url", "origin", bare)
	before := g.runGit(dir, "show-ref", "--head")
	g.runGit(bare, "update-ref", "-d", "refs/heads/preview")
	check(ErrRemoteBranchMissing)
	if before != g.runGit(dir, "show-ref", "--head") {
		t.Fatal("missing counterpart changed local history")
	}
}

type syncRunner struct {
	execx.Runner
	before func(execx.Spec) error
}

func (r syncRunner) Run(ctx context.Context, spec execx.Spec) (execx.Result, error) {
	if err := r.before(spec); err != nil {
		return execx.Result{ExitCode: 1}, err
	}
	return r.Runner.Run(ctx, spec)
}

func TestSyncConflictRecovery(t *testing.T) {
	for _, mode := range []string{"abort", "abort failed", "cancel", "different merge"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			g := newTestGitEnv(t)
			bare := g.initBareRepo("site.git", "main", false)
			dir, other := g.snapshotDir(bare), g.snapshotDir(bare)
			const path = "file with tab\tand newline\n"
			local := g.commitFile(dir, path, "local", "local")
			g.commitFile(other, path, "remote", "other")
			g.runGit(other, "push", "origin", "preview")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			g.client.runner = syncRunner{g.client.runner, func(spec execx.Spec) error {
				switch {
				case spec.Args[0] == "reset":
					t.Fatal("unexpected reset")
				case slices.Equal(spec.Args, []string{"merge", "--abort"}):
					if mode == "abort failed" {
						return errors.New("abort failed")
					}
					if mode == "different merge" {
						t.Fatal("attempted to abort an unrelated merge")
					}
				case spec.Args[0] == "diff" && mode == "cancel":
					cancel()
				case spec.Args[0] == "merge" && mode == "different merge":
					if err := os.WriteFile(filepath.Join(dir, ".git", "MERGE_HEAD"), []byte(local+"\n"), 0600); err != nil {
						t.Fatal(err)
					}
					return errors.New("another merge in progress")
				}
				return nil
			}}
			r, err := g.client.Sync(ctx, dir)
			if r.After != local || r.Changed || r.FailedSource != "origin/preview" || r.Recovery == "" {
				t.Fatalf("lost local progress: %+v, %v", r, err)
			}
			if mode == "different merge" {
				if !errors.Is(err, ErrOperationInProgress) || g.snapshot(dir).Operation != "MERGE_HEAD" {
					t.Fatalf("unrelated merge: %+v, %v", r, err)
				}
				return
			}
			if !errors.Is(err, ErrSyncConflict) || !slices.Equal(r.ConflictingFiles, []string{path}) {
				t.Fatalf("missing conflict: %+v, %v", r, err)
			}
			s := g.snapshot(dir)
			if mode == "abort failed" {
				if r.MergeAborted || s.Operation != "MERGE_HEAD" || !s.Dirty {
					t.Fatalf("unexpected cleanup: %+v, %+v", r, s)
				}
			} else if !r.MergeAborted || s.RequireWorkingBranch(true) != nil || s.Revision != local || g.runGit(dir, "show", "HEAD:"+path) != "local" {
				t.Fatalf("failed recovery: %+v, %+v", r, s)
			}
		})
	}
}

func TestSyncNoAutoStash(t *testing.T) {
	t.Parallel()
	g := newTestGitEnv(t)
	dir := g.snapshotDir(g.initBareRepo("site.git", "main", true))
	base := g.snapshot(dir).Revision
	g.runGit(dir, "config", "merge.autoStash", "true")
	path := filepath.Join(dir, "index.html")
	g.client.runner = syncRunner{g.client.runner, func(spec execx.Spec) error {
		if spec.Args[0] == "merge" {
			if err := os.WriteFile(path, []byte("last minute edit"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	}}
	r, err := g.client.Sync(t.Context(), dir)
	data, readErr := os.ReadFile(path)
	if err == nil || r.Changed || readErr != nil || string(data) != "last minute edit" || g.snapshot(dir).Revision != base || g.runGit(dir, "stash", "list") != "" {
		t.Fatalf("unexpected autostash: %+v, %v, %q, %v", r, err, data, readErr)
	}
}

func TestManagedSyncRechecksDestination(t *testing.T) {
	for _, event := range []string{"fetch", "merge"} {
		t.Run(event, func(t *testing.T) {
			t.Parallel()
			g := newTestGitEnv(t)
			dash := g.initBareRepo("dash.git", "main", false)
			dir, other := g.snapshotDir(dash), g.snapshotDir(dash)
			initial := g.snapshot(dir).Revision
			g.runGit(dir, "remote", "rename", "origin", "pfly")
			working := g.commitFile(other, "preview", "new", "working")
			g.runGit(other, "push", "origin", "preview")
			g.commitFile(other, "live", "new", "live")
			g.runGit(other, "push", "origin", "HEAD:main")
			g.client.runner = syncRunner{g.client.runner, func(spec execx.Spec) error {
				switch {
				case event == "fetch" && slices.Contains(spec.Args, "fetch"):
					g.runGit(dir, "remote", "set-url", "--push", "pfly", "different")
				case event == "merge" && spec.Args[0] == "merge":
					g.runGit(dir, "remote", "add", "origin", dash)
				}
				return nil
			}}
			r, err := g.client.SyncRepository(t.Context(), dir, dash)
			want, failed := initial, "pfly/preview"
			if event == "merge" {
				want, failed = working, ""
			}
			if !errors.Is(err, ErrWorkspaceChanged) || r.After != want || r.FailedSource != failed || g.runGit(dir, "rev-parse", "HEAD") != want {
				t.Fatalf("unexpected sync result: %+v, %v", r, err)
			}
		})
	}
}
