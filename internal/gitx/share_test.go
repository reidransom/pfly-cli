package gitx

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/execx"
)

func TestSaveWorkingVersion(t *testing.T) {
	for _, mode := range []string{"identity", "hook refusal", "hook edit", "hook changes URL", "reversed", "mixed", "edit changed", "branch changed"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			g := newTestGitEnv(t)
			bare := g.initBareRepo("site.git", "main", false)
			dir := g.snapshotDir(bare)
			write := func(path, value string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, path), []byte(value), 0700); err != nil {
					t.Fatal(err)
				}
			}
			write("index.html", "edit")
			if mode == "reversed" || mode == "mixed" {
				g.runGit(dir, "add", "index.html")
				if mode == "mixed" {
					write("unrelated.txt", "unrelated")
				} else {
					write("index.html", "<h1>Live v1</h1>\n")
				}
			}
			start := g.snapshot(dir)
			var want error
			switch mode {
			case "identity":
				g.client.env = execx.MergeEnv(g.env, "GIT_COMMITTER_EMAIL=")
				want = ErrIdentityMissing
			case "hook refusal":
				write(".git/hooks/pre-commit", "#!/bin/sh\necho password=hook-secret >&2\nexit 1\n")
				want = ErrGitCommand
			case "hook edit":
				write(".git/hooks/post-commit", "#!/bin/sh\necho unexpected > new-file\n")
				want = ErrDirtyWorktree
			case "hook changes URL":
				write(".git/hooks/post-commit", "#!/bin/sh\ngit remote set-url origin \"file://$(git remote get-url origin)\"\n")
				want = ErrWorkspaceChanged
			case "reversed", "mixed":
				want = ErrDirtyWorktree
			case "edit changed":
				write("index.html", "new edit")
				want = ErrWorkspaceChanged
			case "branch changed":
				g.runGit(dir, "switch", "-c", "draft")
				want = ErrWorkspaceChanged
			}
			saved, created, err := g.client.SaveWorkingVersion(t.Context(), dir, start, "Save edits")
			if !errors.Is(err, want) || (err != nil && strings.Contains(err.Error(), "hook-secret")) ||
				created != (mode == "hook edit" || mode == "hook changes URL") || saved.Revision != g.snapshot(dir).Revision || created != (saved.Revision != start.Revision) {
				t.Fatalf("unexpected save: %+v created=%v err=%v", saved, created, err)
			}
			if staged := g.runGit(dir, "diff", "--cached", "--name-only"); (staged != "") != (mode == "hook refusal" || mode == "reversed" || mode == "mixed") {
				t.Fatalf("unexpected staged changes: %s", staged)
			}
		})
	}
}
