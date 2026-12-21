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
	mise    []string
	updates []string
	fail    bool
}

func (r *syncTools) Run(ctx context.Context, spec execx.Spec) (execx.Result, error) {
	for _, op := range []string{"ls-remote", "fetch", "merge"} {
		if slices.Contains(spec.Args, op) {
			r.updates = append(r.updates, strings.Join(spec.Args, " "))
		}
	}
	if filepath.Base(spec.Name) == "mise" {
		r.mise = append(r.mise, spec.Dir+" "+strings.Join(spec.Args, " "))
		if r.fail && spec.Args[0] == "install" {
			return execx.Result{ExitCode: 1, Stderr: "DASH_API_TOKEN=private-token"}, errors.New("install failed")
		}
	}
	return r.Runner.Run(ctx, spec)
}

func TestSyncRepositoryLookup(t *testing.T) {
	for _, mode := range []string{"missing", "unmanaged env", "assertion only", "changed assertion", "malformed"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			f := newShareFixture(t, "draft")
			website := f.addFallback()
			remote := "pfly"
			switch mode {
			case "missing":
				f.git("rm", "mise.toml")
				remote = "origin"
			case "unmanaged env":
				f.write("mise.toml", "[[env]]\nLOCAL_ONLY = 'yes'\n")
				remote = "origin"
			case "malformed":
				f.write("mise.toml", "[env]\nPFLY_REPOSITORY = 123\n")
			default:
				f.write("mise.toml", "[env]\nPFLY_REPOSITORY = '"+dashSite+"'\n")
			}
			f.git("commit", "-am", "Configure workspace")
			f.git("switch", "-c", "source")
			if mode == "changed assertion" {
				f.write("mise.toml", "[tools]\n")
			}
			f.git("commit", "--allow-empty", "-am", "Online draft")
			draft := f.git("rev-parse", "HEAD")
			f.git("push", remote, "HEAD:draft")
			want := []string{remote + "/draft"}
			wantMise := 0
			if mode == "changed assertion" {
				f.git("commit", "--allow-empty", "-m", "Online main")
				f.git("push", remote, "HEAD:main")
				want = append(want, remote+"/main")
				wantMise = 2
			}
			tip := f.git("rev-parse", "HEAD")
			f.git("switch", "draft")
			f.git("update-ref", "-d", "refs/remotes/"+remote+"/draft")
			before, forge := f.git("show-ref"), f.git("for-each-ref", "refs/remotes/origin")
			app, out, diag := newIsolatedApp(f.env, f.dir, &spyBrowser{}, &spyAuthService{})
			runner := &syncTools{Runner: &approvalRunner{Runner: app.Runner, f: f, pfly: website}}
			app.Runner = runner
			code := ExecuteCommand(NewRootCommand(app), app, []string{"sync", "--json"})
			var result syncReport
			if err := json.Unmarshal(out.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if mode == "malformed" {
				if code == 0 || result.Error == nil || result.Error.Code != misex.CodeMiseTasksFailed ||
					len(runner.updates)+len(runner.mise) != 0 || f.git("show-ref") != before {
					t.Fatalf("unsafe sync: %s %+v", out, runner)
				}
				return
			}
			if code != 0 || !slices.Equal(result.Integrated, want) || f.git("rev-parse", "HEAD") != tip ||
				f.git("rev-parse", remote+"/draft") != draft || len(runner.mise) != wantMise ||
				remote == "pfly" && forge != f.git("for-each-ref", "refs/remotes/origin") {
				t.Fatalf("unexpected sync: %s %s %+v", out, diag, runner)
			}
		})
	}
}

func TestSyncWorkspace(t *testing.T) {
	requireRealGitAndMise(t)
	for _, scenario := range []string{"unchanged", "updated", "install failure", "symlink",
		"both", "both/human", "partial", "partial/human",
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
			integrated := []string{"origin/draft"}
			if mode == "both" {
				if err := os.WriteFile(filepath.Join(other, "index.html"), []byte("live edit"), 0644); err != nil {
					t.Fatal(err)
				}
				git(other, "commit", "-am", "live change")
				git(other, "push", "origin", "HEAD:main")
				remote = git(other, "rev-parse", "HEAD")
				integrated = append(integrated, "origin/main")
			}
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
				if mode == "both" {
					if code != 0 || out.String() != "Updated draft with changes from the online copy of draft and the Live Website.\n" || diag.Len() != 0 {
						t.Fatalf("two-source sync: %d %s %s", code, out, diag)
					}
					return
				}
				if code != 1 || out.String() != "Updated draft with changes from the online copy of draft.\n" ||
					strings.Contains(diag.String(), "private-token") || strings.Contains(diag.String(), "origin/") ||
					strings.Count(diag.String(), "DASH_API_TOKEN=[REDACTED]") != wantDetails {
					t.Fatalf("partial sync: %d %s %s", code, out, diag)
				}
				wants := []string{"Could not apply changes from the Live Website.", `Conflicting file "index.html"`,
					"Error: Your changes conflict with online changes.", "Your saved work is intact. Reconcile the changes with the other editor before syncing again."}
				if runner.fail {
					wants = append(wants, "Could not install required tools. Check your connection")
				}
				for _, want := range wants {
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
				!slices.Equal(got.Integrated, integrated) || strings.Contains(out.String()+diag.String(), "private-token") {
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
