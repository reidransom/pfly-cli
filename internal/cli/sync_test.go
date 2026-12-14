package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

type syncTools struct {
	execx.Runner
	mise []string
	fail bool
}

func (r *syncTools) Run(ctx context.Context, spec execx.Spec) (execx.Result, error) {
	if filepath.Base(spec.Name) == "mise" {
		r.mise = append(r.mise, spec.Dir+" "+strings.Join(spec.Args, " "))
		if r.fail && spec.Args[0] == "install" {
			return execx.Result{ExitCode: 1, Stderr: "DASH_API_TOKEN=private-token"}, errors.New("install failed")
		}
	}
	return r.Runner.Run(ctx, spec)
}

func TestSyncWorkspace(t *testing.T) {
	requireRealGitAndMise(t)
	for _, scenario := range []string{"unchanged", "updated", "install failure", "symlink", "partial",
		"partial install failure", "partial install failure/human", "partial install failure/verbose"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			mode, format, _ := strings.Cut(scenario, "/")
			env := isolatedToolEnv(t, t.TempDir())
			bare := createBareFixtureRepo(t, env, "site", "[tools]\n")
			parent := t.TempDir()
			dir, other := filepath.Join(parent, "site"), filepath.Join(parent, "other")
			git := func(cwd string, args ...string) string {
				t.Helper()
				return runGitOrFail(t, env, cwd, args...)
			}
			git(parent, "clone", bare, dir)
			git(parent, "clone", bare, other)
			git(dir, "switch", "-c", "draft")
			git(other, "switch", "-c", "draft")
			if err := os.Mkdir(filepath.Join(dir, "nested"), 0755); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(other, "mise.toml")
			switch mode {
			case "symlink":
				git(other, "rm", "mise.toml")
				if err := os.Symlink("index.html", file); err != nil {
					t.Fatal(err)
				}
			case "unchanged":
				file = filepath.Join(other, "index.html")
				fallthrough
			default:
				if err := os.WriteFile(file, []byte("# updated\n"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			git(other, "add", ".")
			git(other, "commit", "-m", "shared change")
			git(other, "push", "origin", "draft")
			remote := git(other, "rev-parse", "HEAD")
			partial := strings.HasPrefix(mode, "partial")
			if partial {
				git(other, "switch", "main")
				for _, cwd := range []string{other, dir} {
					if err := os.WriteFile(filepath.Join(cwd, "index.html"), []byte(cwd), 0644); err != nil {
						t.Fatal(err)
					}
					git(cwd, "commit", "-am", "conflicting edit")
				}
				git(other, "push", "origin", "main")
			}
			before := git(dir, "rev-parse", "HEAD")
			app, out, diag := newIsolatedApp(env, parent, &spyBrowser{}, &spyAuthService{})
			runner := &syncTools{Runner: app.Runner, fail: strings.Contains(mode, "failure")}
			app.Runner = runner
			if format != "" {
				args := []string{"sync", "--dir", "site/nested"}
				wantDetails := 0
				if format == "verbose" {
					args = append(args, "--verbose")
					wantDetails = 1
				}
				code := ExecuteCommand(NewRootCommand(app), app, args)
				if code != 1 || !strings.Contains(out.String(), "Updated draft") || strings.Contains(diag.String(), "private-token") ||
					strings.Count(diag.String(), "DASH_API_TOKEN=[REDACTED]") != wantDetails {
					t.Fatalf("partial sync: %d %s %s", code, out, diag)
				}
				for _, want := range []string{`Conflicting file "index.html"`, "Error: Your changes conflict with online changes.",
					"Your saved work is intact. Reconcile", "Could not install required tools. Check your connection"} {
					if strings.Count(diag.String(), want) != 1 {
						t.Errorf("expected %q once: %s", want, diag)
					}
				}
				return
			}
			code := ExecuteCommand(NewRootCommand(app), app, []string{"sync", "--json", "--verbose", "--dir", "site/nested"})
			var got struct {
				OK      bool
				Command string
				syncReport
			}
			if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Command != "sync" || got.OK != (code == 0) || got.OK != (got.Error == nil) ||
				!got.Changed || got.Before != before || got.After != git(dir, "rev-parse", "HEAD") || got.Branch != "draft" ||
				!slices.Equal(got.Integrated, []string{"origin/draft"}) || strings.Contains(out.String()+diag.String(), "private-token") {
				t.Fatalf("unexpected sync report: %v, %d %s %s", err, code, out, diag)
			}
			if mode == "unchanged" || mode == "symlink" {
				if len(runner.mise) > 0 {
					t.Fatalf("unexpected preparation %v", runner.mise)
				}
			} else if !slices.Equal(runner.mise, []string{dir + " trust " + filepath.Join(dir, "mise.toml"), dir + " install"}) {
				t.Fatalf("unexpected preparation %v", runner.mise)
			}
			if partial {
				if got.FailedSource != "origin/main" || got.Error == nil || got.Error.Code != gitx.CodeSyncConflict || !got.MergeAborted ||
					!slices.Equal(got.ConflictingFiles, []string{"index.html"}) || git(dir, "rev-parse", "HEAD^1", "HEAD^2") != before+"\n"+remote {
					t.Fatalf("missing partial progress: %s", out)
				}
			} else if got.After != remote || got.OK != (!runner.fail && mode != "symlink") {
				t.Fatalf("unexpected result %s", out)
			}
			if runner.fail && (got.SetupError == nil || got.SetupError.Code != misex.CodeMiseInstall ||
				got.SetupError.Message != "Could not install required tools." || got.SetupError.Details != "DASH_API_TOKEN=[REDACTED]") ||
				mode == "symlink" && got.Error.Code != misex.CodeMissingMiseTOML {
				t.Fatalf("expected setup error: %s", out)
			}
			if s, err := gitx.New(gitx.Options{Env: env}).Snapshot(t.Context(), dir); err != nil || s.RequireWorkingBranch(true) != nil || s.Branch != "draft" {
				t.Fatalf("unexpected workspace: %+v, %v", s, err)
			}
			if mode == "updated" {
				app, out, diag := newIsolatedApp(env, dir, &spyBrowser{}, &spyAuthService{})
				if code := ExecuteCommand(NewRootCommand(app), app, []string{"sync"}); code != 0 || !strings.Contains(out.String(), "up to date") || diag.Len() != 0 {
					t.Fatalf("unexpected replay: %d %s %s", code, out, diag)
				}
				assertNoGitOrMiseJargon(t, out.String())
			}
		})
	}
}
