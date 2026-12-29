package gitx

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDetachedCheckoutReachable(t *testing.T) {
	for _, proof := range []string{"branch", "lightweight", "annotated", "fresh tip", "local only", "blob tag", "forge only"} {
		t.Run(proof, func(t *testing.T) {
			t.Parallel()
			g := newTestGitEnv(t)
			ctx := t.Context()
			website := g.initBareRepo("site.git", "trunk", false)
			forge := g.initBareRepo("forge.git", "main", false)
			dir := g.snapshotDir(website)
			g.runGit(dir, "remote", "rename", "origin", "pfly")
			g.runGit(dir, "remote", "add", "origin", forge)
			selected := g.commitFile(dir, "index.html", "selected", "historical version")
			g.runGit(dir, "tag", "local")
			g.commitFile(dir, "index.html", "later", "next version")
			ref := "refs/heads/preview"
			switch proof {
			case "branch", "fresh tip":
				g.runGit(dir, "push", "pfly", "preview")
				if proof == "fresh tip" {
					other := filepath.Join(t.TempDir(), "other")
					g.runGit("", "clone", "--branch=preview", website, other)
					g.commitFile(other, "another", "fresh", "another editor")
					g.runGit(other, "push", "origin", "preview")
				}
			case "annotated", "lightweight", "blob tag":
				ref = "refs/tags/release"
				switch proof {
				case "annotated":
					g.runGit(dir, "tag", "-a", "release", "-m", "only remote proof")
				case "lightweight":
					g.runGit(dir, "tag", "release", selected)
				case "blob tag":
					g.runGit(dir, "tag", "release", selected+":index.html")
				}
				g.runGit(dir, "push", "pfly", ref)
			case "forge only":
				g.runGit(dir, "push", "origin", "preview")
			}
			g.runGit(dir, "switch", "--detach", selected)
			s, err := g.client.SnapshotWithContract(ctx, dir, website)
			if err != nil || s.Branch != "" || s.Revision != selected {
				t.Fatalf("snapshot %+v: %v", s, err)
			}
			local, online, other := g.runGit(dir, "show-ref", "--head"), g.runGit(website, "show-ref"), g.runGit(forge, "show-ref")
			state, err := g.client.SyncCheckout(ctx, dir, s)
			want := proof != "local only" && proof != "forge only" && proof != "blob tag"
			if (err == nil) != want || state != PushNotAttempted {
				t.Fatalf("unexpected proof: %s %v", state, err)
			}
			if g.runGit(dir, "show-ref", "--head") != local || g.runGit(website, "show-ref") != online || g.runGit(forge, "show-ref") != other {
				t.Fatal("detached proof changed refs")
			}
			if want {
				g.runGit(website, "update-ref", "-d", ref)
				if err := g.client.VerifyCheckout(ctx, dir, s); !errors.Is(err, ErrUnreachableCommit) {
					t.Fatalf("lost proof: %v", err)
				}
			}
		})
	}
}

func TestCheckoutStopsOnChange(t *testing.T) {
	t.Parallel()
	g := newTestGitEnv(t)
	bare := g.initBareRepo("site.git", "trunk", false)
	dir := g.snapshotDir(bare)
	g.runGit(dir, "branch", "-m", "feature/new-header")
	s := g.snapshot(dir)
	if state, err := g.client.SyncCheckout(t.Context(), dir, s); state != PushUpdated || err != nil || g.runGit(bare, "rev-parse", s.Branch) != s.Revision {
		t.Fatalf("slash branch: %s %v", state, err)
	}
	g.runGit(dir, "switch", "--detach")
	if err := g.client.VerifyCheckout(t.Context(), dir, s); !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("branch change: %v", err)
	}
	s = g.snapshot(dir)
	if err := os.Rename(bare, bare+".gone"); err != nil {
		t.Fatal(err)
	}
	if err := g.client.VerifyCheckout(t.Context(), dir, s); !errors.Is(err, ErrGitCommand) {
		t.Fatalf("inaccessible remote: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "unsaved"), []byte("local edit"), 0600); err != nil {
		t.Fatal(err)
	}
	if state, err := g.client.SyncCheckout(t.Context(), dir, s); state != PushNotAttempted || !errors.Is(err, ErrDetachedHead) {
		t.Fatalf("dirty detached checkout: %s %v", state, err)
	}
}

func TestCheckoutSummaryIncludesNewAndDeletedFiles(t *testing.T) {
	t.Parallel()
	g := newTestGitEnv(t)
	dir := g.snapshotDir(g.initBareRepo("site.git", "main", false))
	if err := os.Remove(filepath.Join(dir, "index.html")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new page"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	s, created, err := g.client.SaveWorkingVersion(t.Context(), dir, g.snapshot(dir), "save")
	if err != nil || !created {
		t.Fatalf("save: %v", err)
	}
	summary, err := g.client.CommitSummary(t.Context(), dir, s.Revision)
	if err != nil || !strings.Contains(summary, "D\tindex.html") || !strings.Contains(summary, "A\tnew page") {
		t.Fatalf("review: %q %v", summary, err)
	}
}
