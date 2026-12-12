package gitx

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/execx"
)

func TestPushOnlyPinnedBranch(t *testing.T) {
	t.Parallel()
	g := newTestGitEnv(t)
	ctx := t.Context()
	bare := g.initBareRepo("site.git", "main", false)
	local, other := g.snapshotDir(bare), g.snapshotDir(bare)
	base := g.snapshot(local)
	first := g.commitFile(local, "edit", "first", "first")
	g.runGit(local, "tag", "-a", "release", "-m", "tag")
	g.runGit(local, "branch", "-f", "main", first)
	g.runGit(local, "config", "push.followTags", "true")
	g.runGit(local, "config", "push.default", "matching")
	g.runGit(local, "config", "remote.origin.push", "refs/heads/*:refs/heads/*")
	g.runGit(local, "config", "remote.origin.mirror", "true")
	if state, err := g.client.Push(ctx, local, base, true); state != PushNotAttempted || !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("stale snapshot: %q %v", state, err)
	}
	if state, err := g.client.Push(ctx, local, g.snapshot(local), true); state != PushUpdated || err != nil {
		t.Fatalf("first push: %q %v", state, err)
	}
	if got := g.runGit(local, "rev-parse", "--symbolic-full-name", "@{upstream}"); got != "refs/remotes/origin/preview" {
		t.Fatalf("upstream %q", got)
	}
	if state, err := g.client.Push(ctx, local, g.snapshot(local), false); state != PushUpToDate || err != nil {
		t.Fatalf("repeat push: %q %v", state, err)
	}
	second := g.commitFile(local, "edit", "second", "second")
	if state, err := g.client.Push(ctx, local, g.snapshot(local), false); state != PushUpdated || err != nil {
		t.Fatalf("fast-forward: %q %v", state, err)
	}
	g.commitFile(other, "different", "other", "other")
	if state, err := g.client.Push(ctx, other, g.snapshot(other), true); state != PushRejected || !errors.Is(err, ErrSyncRequired) {
		t.Fatalf("stale push: %q %v", state, err)
	}
	hook := "#!/bin/sh\necho 'scope denied https://user:hunter2@example.invalid/site.git' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bare, "hooks", "pre-receive"), []byte(hook), 0700); err != nil {
		t.Fatal(err)
	}
	g.commitFile(local, "edit", "third", "third")
	if state, err := g.client.Push(ctx, local, g.snapshot(local), false); state != PushRejected || !errors.Is(err, ErrAccessDenied) || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("permission denial: %q %v", state, err)
	}
	if refs := g.runGit(bare, "show-ref"); refs != base.Revision+" refs/heads/main\n"+second+" refs/heads/preview" {
		t.Fatalf("unexpected refs after push: %s", refs)
	}
}

func TestRefuseAmbiguousPush(t *testing.T) {
	t.Parallel()
	g := newTestGitEnv(t)
	bare := g.initBareRepo("site.git", "main", false)
	dir := g.snapshotDir(bare)
	s := g.snapshot(dir)
	g.runGit(dir, "remote", "set-url", "--push", "origin", "https://user:hunter2@example.invalid/site.git")
	for _, urls := range []string{"distinct", "multiple"} {
		if urls == "multiple" {
			g.runGit(dir, "remote", "set-url", "--push", "origin", bare)
			g.runGit(dir, "remote", "set-url", "--push", "--add", "origin", bare)
		}
		if state, err := g.client.Push(t.Context(), dir, s, true); state != PushNotAttempted || !errors.Is(err, ErrPushDestination) || strings.Contains(err.Error(), "hunter2") {
			t.Fatalf("%s URLs: %s %v", urls, state, err)
		}
	}
	if refs := g.runGit(bare, "show-ref"); refs != s.Revision+" refs/heads/main" {
		t.Fatalf("unexpected remote update: %s", refs)
	}
}

func TestUnverifiedPush(t *testing.T) {
	spec := strings.Repeat("a", 40) + ":refs/heads/preview"
	success := "*\t" + spec + "\t[new branch]\n"
	for _, tc := range []struct {
		stdout string
		exit   int
	}{
		{"", 0},
		{success, 1},
		{success + success, 0},
		{strings.Replace(success, "preview", "main", 1), 0},
		{"!\t" + spec + "\t[remote failure] (remote failed to report status)\n", 1},
	} {
		var runErr error
		if tc.exit != 0 {
			runErr = errors.New("interrupted")
		}
		state, err := pushOutcome(spec, execx.Result{Stdout: tc.stdout, ExitCode: tc.exit}, runErr)
		if state != PushUnknown || !errors.Is(err, ErrPushUnknown) {
			t.Fatalf("unexpected push result for %+v: %q %v", tc, state, err)
		}
	}
}

func TestPushMainRequiresExpectedBase(t *testing.T) {
	t.Parallel()
	g := newTestGitEnv(t)
	bare := g.initBareRepo("site.git", "main", false)
	dir := g.snapshotDir(bare)
	g.runGit(dir, "checkout", "main")
	g.commitFile(dir, "index.html", "reviewed", "reviewed")
	reviewed := g.snapshot(dir)
	if state, err := g.client.Push(t.Context(), dir, reviewed, false); state != PushUpdated || err != nil {
		t.Fatalf("push main: %s %v", state, err)
	}
	if state, err := g.client.Push(t.Context(), dir, reviewed, false); state != PushNotAttempted || !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("stale base: %s %v", state, err)
	}
	if refs := g.runGit(bare, "show-ref"); refs != reviewed.Revision+" refs/heads/main" {
		t.Fatalf("unexpected remote refs: %s", refs)
	}
}
