package gitx

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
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

func TestFallbackRemoteOperations(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	g := newTestGitEnv(t)
	dash := g.initBareRepo("dash.git", "main", false)
	forge := g.initBareRepo("forge.git", "trunk", false)
	dir, other := g.snapshotDir(dash), g.snapshotDir(dash)
	g.runGit(dir, "remote", "rename", "origin", "pfly")
	g.runGit(dir, "remote", "add", "origin", forge)
	g.runGit(dir, "fetch", "origin")
	g.runGit(dir, "remote", "set-head", "origin", "trunk")
	originRefs := g.runGit(dir, "for-each-ref", "refs/remotes/origin")
	forgeRefs := g.runGit(forge, "show-ref")
	g.runGit(dir, "config", "remote.pfly.mirror", "true")

	working := g.commitFile(other, "mise.toml", "[tools]\n", "online edit")
	g.runGit(other, "push", "origin", "preview")
	live := g.commitFile(other, "index.html", "online", "live edit")
	g.runGit(other, "push", "origin", "HEAD:main")
	if got, exists, err := g.client.RemoteHeadFor(ctx, dir, "pfly", "main"); err != nil || !exists || got != live {
		t.Fatalf("remote main: %s %t %v", got, exists, err)
	}
	r, err := g.client.SyncRepository(ctx, dir, dash)
	if err != nil || r.After != live || !slices.Equal(r.Integrated, []string{"pfly/preview", "pfly/main"}) {
		t.Fatalf("sync: %+v %v", r, err)
	}
	if changed, err := g.client.SyncConfigChanged(ctx, dir, r); err != nil || !changed {
		t.Fatalf("config after sync: %t %v", changed, err)
	}
	s, err := g.client.SnapshotWithContract(ctx, dir, dash)
	if err != nil || s.OriginMain != live || s.OriginBranch != working || s.ComparisonRef != "pfly/preview" || s.DefaultBranch != "main" {
		t.Fatalf("snapshot after fetch: %+v %v", s, err)
	}

	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	s, created, err := g.client.SaveWorkingVersion(ctx, dir, s, "my work")
	if err != nil || !created || s.Remote != "pfly" || !s.managed {
		t.Fatalf("save: %+v %t %v", s, created, err)
	}
	if state, err := g.client.Push(ctx, dir, s, false); state != PushUpdated || err != nil {
		t.Fatalf("push: %s %v", state, err)
	}
	if err := g.client.VerifyDeploy(ctx, dir, s); err != nil {
		t.Fatal(err)
	}
	p, err := g.client.SwitchForPublish(ctx, dir, s, live)
	if err != nil || p.Live.Remote != "pfly" || !p.Live.managed {
		t.Fatalf("publish checkout: %+v %v", p.Live, err)
	}
	if state, err := g.client.PushPublication(ctx, dir, p.Live, dash, ""); state != PushUpdated || err != nil {
		t.Fatalf("live push: %s %v", state, err)
	}
	if branch, err := g.client.RestorePublish(ctx, dir, p, false); err != nil || branch != "preview" {
		t.Fatalf("restore: %s %v", branch, err)
	}
	if got := g.runGit(dash, "show-ref"); got != s.Revision+" refs/heads/main\n"+s.Revision+" refs/heads/preview" {
		t.Fatalf("unexpected Dash refs: %s", got)
	}
	if originRefs != g.runGit(dir, "for-each-ref", "refs/remotes/origin") || forgeRefs != g.runGit(forge, "show-ref") {
		t.Fatal("modified forge refs")
	}
}

func TestFallbackPushRejectsCrossRemoteMapping(t *testing.T) {
	t.Parallel()
	g := newTestGitEnv(t)
	bare := g.initBareRepo("dash.git", "main", false)
	dir := g.snapshotDir(bare)
	g.runGit(dir, "remote", "add", "pfly", bare)
	g.runGit(dir, "remote", "set-url", "origin", "forge")
	g.runGit(dir, "config", "remote.pfly.fetch", "+refs/heads/*:refs/remotes/origin/*")
	s, err := g.client.SnapshotWithContract(t.Context(), dir, bare)
	if err != nil {
		t.Fatal(err)
	}
	if state, err := g.client.Push(t.Context(), dir, s, false); state != PushNotAttempted || !errors.Is(err, ErrPushDestination) {
		t.Fatalf("push with origin mapping: %q, %v", state, err)
	}
	if g.runGit(bare, "show-ref") != s.Revision+" refs/heads/main" || g.runGit(dir, "for-each-ref", "refs/remotes/origin/preview") != "" {
		t.Fatal("modified refs")
	}
}

func TestPushUpstreamTracking(t *testing.T) {
	for _, tc := range []struct {
		name, remote, upstream, want string
	}{
		{"existing", "pfly", "origin", "origin"},
		{"pruned", "pfly", "origin", "origin"},
		{"unset", "pfly", "", "pfly"},
		{"origin retains previous behavior", "origin", "pfly", "origin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newTestGitEnv(t)
			dir := g.snapshotDir(g.initBareRepo("forge.git", "main", false))
			g.runGit(dir, "remote", "add", "pfly", g.initBareRepo("dash.git", "main", false))
			if tc.upstream != "" {
				ref := "refs/remotes/" + tc.upstream + "/preview"
				g.runGit(dir, "update-ref", ref, "HEAD")
				g.runGit(dir, "branch", "--set-upstream-to="+ref, "preview")
				if tc.name == "pruned" {
					g.runGit(dir, "update-ref", "-d", ref)
				}
			}
			s, err := g.client.SnapshotFor(t.Context(), dir, tc.remote)
			if err != nil {
				t.Fatal(err)
			}
			if state, err := g.client.Push(t.Context(), dir, s, true); err != nil || state != PushUpdated {
				t.Fatalf("push: %s %v", state, err)
			}
			remote := g.runGit(dir, "config", "--get", "branch.preview.remote")
			merge := g.runGit(dir, "config", "--get", "branch.preview.merge")
			if remote != tc.want || merge != "refs/heads/preview" {
				t.Fatalf("upstream = %s %s, want %s refs/heads/preview", remote, merge, tc.want)
			}
		})
	}
}
