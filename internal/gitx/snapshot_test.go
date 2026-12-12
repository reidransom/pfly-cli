package gitx

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/execx"
)

func (g *testGitEnv) snapshotDir(origin string) string {
	g.t.Helper()
	dir := filepath.Join(g.t.TempDir(), "working copy")
	g.runGit("", "clone", origin, dir)
	g.runGit(dir, "checkout", "-b", "preview")
	return dir
}

func (g *testGitEnv) snapshot(dir string) Snapshot {
	g.t.Helper()
	s, err := g.client.Snapshot(g.t.Context(), dir)
	if err != nil {
		g.t.Fatal(err)
	}
	return s
}

func TestLocalSnapshot(t *testing.T) {
	t.Parallel()
	g := newTestGitEnv(t)
	bare := g.initBareRepo("example.git", "main", false)
	dir := g.snapshotDir(bare)
	s := g.snapshot(dir)
	if s.Branch != "preview" || s.Origin != NormalizeRepoURL(bare) || s.LocalMain != s.Revision || s.OriginMain != s.Revision ||
		s.UpstreamExists || s.ComparisonRef != "origin/main" || *s.Ahead != 0 || *s.Behind != 0 || s.RequireWorkingBranch(true) != nil {
		t.Fatalf("unexpected snapshot %+v", s)
	}
	g.runGit(dir, "remote", "set-head", "origin", "-d")
	g.runGit(dir, "tag", "preview")
	if s := g.snapshot(dir); s.DefaultBranch != "main" || s.Branch != "preview" {
		t.Fatalf("ambiguous or missing local refs: %+v", s)
	}
	name := "contains spaces\n# branch.head main"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, action := range [][]string{nil, {"add", name}, {"commit", "-m", "added"}, {"rm", name}} {
		if action != nil {
			g.runGit(dir, action...)
			if action[0] == "commit" {
				if err := os.Remove(filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
			}
		}
		s := g.snapshot(dir)
		if !s.Dirty || !errors.Is(s.RequireWorkingBranch(true), ErrDirtyWorktree) || s.RequireWorkingBranch(false) != nil || s.Branch != "preview" {
			t.Fatalf("after %v: %+v", action, s)
		}
	}
	g.runGit(dir, "commit", "-m", "deleted")
	g.runGit(dir, "checkout", "--detach")
	if s := g.snapshot(dir); s.Dirty || s.Branch != "" || !errors.Is(s.RequireWorkingBranch(false), ErrDetachedHead) || *s.Ahead != 2 {
		t.Fatalf("detached: %+v", s)
	}
	g.runGit(dir, "checkout", "main")
	if err := g.snapshot(dir).RequireWorkingBranch(true); !errors.Is(err, ErrInvalidBranchName) {
		t.Fatalf("main not protected: %v", err)
	}
	g.runGit(dir, "remote", "remove", "origin")
	if s := g.snapshot(dir); s.Origin != "" || s.ComparisonRef != "" || s.Ahead != nil || s.Behind != nil {
		t.Fatalf("missing origin: %+v", s)
	}
	empty := t.TempDir()
	g.runGit(empty, "init")
	if s := g.snapshot(empty); s.Revision != "" || !errors.Is(s.RequireWorkingBranch(false), ErrUnbornHead) {
		t.Fatalf("unborn: %+v", s)
	}
}

func TestSnapshotUnfinishedOperation(t *testing.T) {
	t.Parallel()
	g := newTestGitEnv(t)
	dir := g.snapshotDir(g.initBareRepo("test.git", "main", true))
	g.commitFile(dir, "index.html", "edit", "conflicting edit")
	if res, err := g.client.execGit(t.Context(), dir, "merge", "origin/preview"); err == nil || res.ExitCode != 1 {
		t.Fatalf("expected merge conflict: %+v %v", res, err)
	}
	for _, op := range []string{"MERGE_HEAD", "unresolved index"} {
		s := g.snapshot(dir)
		if s.Operation != op || !errors.Is(s.RequireWorkingBranch(false), ErrOperationInProgress) {
			t.Fatalf("expected %s: %+v", op, s)
		}
		if op == "MERGE_HEAD" {
			g.runGit(dir, "merge", "--quit")
		}
	}
}

func TestFetchRemoteHeads(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	g := newTestGitEnv(t)
	bare := g.initBareRepo("test.git", "main", false)
	local, other := g.snapshotDir(bare), g.snapshotDir(bare)
	old := g.snapshot(local)
	remote := g.commitFile(other, "edit.txt", "remote", "other editor")
	g.runGit(other, "tag", "unrelated")
	g.runGit(other, "push", "origin", "preview", "HEAD:refs/heads/extra", "--tags")
	rev := g.commitFile(local, "local.txt", "local", "local editor")
	if s := g.snapshot(local); s.UpstreamExists || *s.Ahead != 1 || *s.Behind != 0 {
		t.Fatalf("unexpected network refresh: %+v", s)
	}
	heads, err := g.client.Fetch(ctx, local, "preview")
	if err != nil || heads.Working != remote || heads.Main != old.Revision {
		t.Fatalf("fresh heads %+v: %v", heads, err)
	}
	if s := g.snapshot(local); !s.UpstreamExists || s.ComparisonRef != "origin/preview" || *s.Ahead != 1 || *s.Behind != 1 ||
		s.OriginBranch != remote || s.Revision != rev || s.Dirty {
		t.Fatalf("divergent: %+v", s)
	}
	if ok, err := g.client.IsAncestor(ctx, local, heads.Main, rev); err != nil || !ok {
		t.Fatalf("main ancestor: %v, %v", ok, err)
	}
	if ok, err := g.client.IsAncestor(ctx, local, remote, rev); err != nil || ok {
		t.Fatalf("diverged ancestor: %v, %v", ok, err)
	}
	if refs := g.runGit(local, "for-each-ref", "refs/tags", "refs/remotes/origin/extra"); refs != "" {
		t.Fatalf("unrelated refs fetched: %s", refs)
	}
	g.runGit(bare, "symbolic-ref", "HEAD", "refs/heads/preview")
	if _, err := g.client.Fetch(ctx, local, "preview"); !errors.Is(err, ErrDefaultBranchMismatch) {
		t.Fatalf("remote default: %v", err)
	}
	g.runGit(local, "remote", "set-head", "origin", "preview")
	if err := g.snapshot(local).RequireWorkingBranch(true); !errors.Is(err, ErrDefaultBranchMismatch) {
		t.Fatalf("local default: %v", err)
	}
	g.runGit(local, "remote", "set-head", "origin", "main")
	g.runGit(bare, "symbolic-ref", "HEAD", "refs/heads/main")
	g.runGit(other, "push", "origin", "--delete", "preview")
	if h, err := g.client.Fetch(ctx, local, "preview"); err != nil || h.Working != "" {
		t.Fatalf("deleted remote working branch: %+v %v", h, err)
	}
	g.runGit(bare, "update-ref", "-d", "refs/heads/main")
	if _, err := g.client.Fetch(ctx, local, "preview"); !errors.Is(err, ErrRemoteMainMissing) {
		t.Fatalf("missing remote main: %v", err)
	}
	g.runGit(local, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing"))
	if _, err := g.client.Fetch(ctx, local, "preview"); !errors.Is(err, ErrGitCommand) {
		t.Fatalf("inaccessible remote: %v", err)
	}
}

func TestWriterLock(t *testing.T) {
	if dir := os.Getenv("PFLY_LOCK_TEST_DIR"); dir != "" {
		if _, err := New(Options{}).LockWriter(t.Context(), dir); err != nil {
			t.Fatal(err)
		}
		// Interrupt the owner without a deferred Close.
		os.Exit(23)
	}
	t.Parallel()
	g := newTestGitEnv(t)
	ctx := t.Context()
	dir := g.snapshotDir(g.initBareRepo("example.git", "main", false))
	linked := filepath.Join(t.TempDir(), "linked\nworkspace")
	if err := g.client.CheckMainAvailable(ctx, dir); err != nil {
		t.Fatal(err)
	}
	g.runGit(dir, "worktree", "add", linked, "main")
	if err := g.client.CheckMainAvailable(ctx, dir); !errors.Is(err, ErrWorkspaceBusy) {
		t.Fatalf("main availability: %v", err)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestWriterLock$")
	child.Env = execx.MergeEnv(g.env, "PFLY_LOCK_TEST_DIR="+linked)
	if out, err := child.CombinedOutput(); err == nil || child.ProcessState.ExitCode() != 23 {
		t.Fatalf("child process: %s %v", out, err)
	}
	lock, err := g.client.LockWriter(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := g.client.LockWriter(ctx, linked); !errors.Is(err, ErrWorkspaceBusy) {
		t.Fatalf("linked worktree lock: %v", err)
	}
}

func TestOriginIdentity(t *testing.T) {
	for _, origin := range []string{"https://user:secret@EXAMPLE.COM/path.git?auth=secret#secret", "ssh://secret@example.com/path.git", "secret@example.com:path.git"} {
		id := originIdentity(".", origin)
		if !strings.HasSuffix(id, "example.com/path") || strings.Contains(id, "secret") {
			t.Fatalf("unsafe identity %q", id)
		}
	}
}
