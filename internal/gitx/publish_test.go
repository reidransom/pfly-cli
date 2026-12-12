package gitx

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPublishRestoreGuards(t *testing.T) {
	for _, mode := range []string{"changed main", "changed source", "linked worktree", "new edits"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			g := newTestGitEnv(t)
			ctx := t.Context()
			dir := g.snapshotDir(g.initBareRepo("site.git", "main", false))
			g.commitFile(dir, "update", "draft", "working version")
			s := g.snapshot(dir)
			p, err := g.client.SwitchForPublish(ctx, dir, s, s.OriginMain)
			if err != nil || p.Live.Revision != s.Revision || p.Live.Branch != "main" {
				t.Fatalf("switch failed: %+v %v", p, err)
			}
			branch, main := "main", s.Revision
			switch mode {
			case "changed main":
				g.runGit(dir, "switch", "preview")
				branch = "preview"
				main = g.runGit(dir, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "another writer")
				g.runGit(dir, "update-ref", "refs/heads/main", main)
			case "changed source":
				g.runGit(dir, "update-ref", "refs/heads/preview", s.OriginMain)
			case "linked worktree":
				g.runGit(dir, "switch", "preview")
				branch = "preview"
				g.runGit(dir, "worktree", "add", filepath.Join(t.TempDir(), "other"), "main")
			case "new edits":
				if err := os.WriteFile(filepath.Join(dir, "edit"), []byte("later"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := g.client.RestorePublish(ctx, dir, p, true)
			after := g.snapshot(dir)
			if err == nil || got != branch || after.Branch != branch || after.LocalMain != main || after.Dirty != (mode == "new edits") {
				t.Fatalf("unsafe restore: %s %v %+v", got, err, after)
			}
		})
	}
}

func TestPublishFastForwardFailure(t *testing.T) {
	t.Parallel()
	g := newTestGitEnv(t)
	ctx := t.Context()
	dir := g.snapshotDir(g.initBareRepo("site.git", "main", false))
	g.runGit(dir, "commit", "--allow-empty", "-m", "working version")
	g.runGit(dir, "branch", "-D", "main")
	// A post-checkout hook prevents updating the newly created main.
	hook := "#!/bin/sh\nif test \"$(git branch --show-current)\" = main; then touch .git/refs/heads/main.lock; else rm -f .git/refs/heads/main.lock; fi\n"
	if err := os.WriteFile(filepath.Join(dir, ".git/hooks/post-checkout"), []byte(hook), 0700); err != nil {
		t.Fatal(err)
	}
	s := g.snapshot(dir)
	p, err := g.client.SwitchForPublish(ctx, dir, s, s.OriginMain)
	if err == nil {
		t.Fatal("expected a failed advance")
	}
	branch, err := g.client.RestorePublish(ctx, dir, p, true)
	after := g.snapshot(dir)
	if err != nil || branch != s.Branch || after.LocalMain != "" || after.Dirty || after.Revision != s.Revision {
		t.Fatalf("unexpected recovery: %s %v %+v", branch, err, after)
	}
}
