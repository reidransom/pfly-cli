package gitx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestBuildTreePinnedCheckout(t *testing.T) {
	for _, project := range []string{".", "pages/site"} {
		t.Run(project, func(t *testing.T) {
			t.Parallel()
			g := newTestGitEnv(t)
			dir := g.snapshotDir(g.initBareRepo("site.git", "main", false))
			page := filepath.Join(project, "page.html")
			g.commitFile(dir, ".gitignore", "dist/\n", "exclude output")
			g.commitFile(dir, ".gitattributes", "page.html export-ignore\n", "archive exclusions")
			g.commitFile(dir, "mise.toml", "old settings", "settings")
			old := g.commitFile(dir, page, "old page", "old revision")
			g.commitFile(dir, "mise.toml", "new settings", "settings")
			g.commitFile(dir, page, "new page", "new revision")
			out := filepath.Join(dir, project, "dist")
			if err := os.Mkdir(out, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(out, "stale"), []byte("ignored"), 0600); err != nil {
				t.Fatal(err)
			}
			for _, version := range []string{"new", "old"} {
				if version == "old" {
					g.runGit(dir, "switch", "--detach", old)
				}
				s := g.snapshot(dir)
				refs := g.runGit(dir, "show-ref", "--head")
				index := g.runGit(dir, "ls-files", "--stage")
				for _, outcome := range []error{nil, errors.New("build failed"), context.Canceled} {
					ctx, cancel := context.WithCancel(t.Context())
					var tree string
					err := g.client.WithBuildTree(ctx, dir, s, func(root string) error {
						tree = root
						if root == dir {
							t.Fatal("building in user workspace")
						}
						for _, file := range []string{".git", filepath.Join(project, "dist")} {
							if _, err := os.Stat(filepath.Join(root, file)); !os.IsNotExist(err) {
								t.Fatalf("unexpected build input %s: %v", file, err)
							}
						}
						data, err := os.ReadFile(filepath.Join(root, page))
						if err != nil || string(data) != version+" page" {
							t.Fatalf("wrong page: %s %v", data, err)
						}
						config, err := os.ReadFile(filepath.Join(root, "mise.toml"))
						if err != nil || string(config) != version+" settings" {
							t.Fatalf("wrong settings: %s %v", config, err)
						}
						if err := os.WriteFile(filepath.Join(root, page), []byte("generated"), 0600); err != nil {
							t.Fatal(err)
						}
						if outcome == context.Canceled {
							cancel()
							return ctx.Err()
						}
						return outcome
					})
					cancel()
					if tree == "" || !errors.Is(err, outcome) {
						t.Fatalf("build %s: %v", tree, err)
					}
					if _, err := os.Stat(tree); !os.IsNotExist(err) {
						t.Fatalf("tree not cleaned: %v", err)
					}
					if after := g.snapshot(dir); after.Dirty || after.Branch != s.Branch || refs != g.runGit(dir, "show-ref", "--head") || index != g.runGit(dir, "ls-files", "--stage") {
						t.Fatalf("altered workspace: %+v", after)
					}
				}
			}
		})
	}
}

func TestBuildTreeRejectsChanges(t *testing.T) {
	t.Parallel()
	g := newTestGitEnv(t)
	remote := g.initBareRepo("site.git", "main", false)
	dir := g.snapshotDir(remote)
	s := g.snapshot(dir)
	check := func(dir string, s Snapshot) {
		t.Helper()
		if err := g.client.WithBuildTree(t.Context(), dir, s, func(string) error {
			t.Fatal("built substituted checkout")
			return nil
		}); err == nil {
			t.Fatal("accepted checkout change")
		}
	}
	check(g.snapshotDir(remote), s)
	check(dir, Snapshot{})
	g.runGit(dir, "switch", "--detach")
	check(dir, s)
	s = g.snapshot(dir)
	if err := os.WriteFile(filepath.Join(dir, "new"), []byte("edit"), 0600); err != nil {
		t.Fatal(err)
	}
	check(dir, s)
}
