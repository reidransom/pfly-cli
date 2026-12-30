package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

const baseLocalTasks = `[tasks.preview]
run = "true"
[tasks.local-status]
run = "true"
`

const shareConfig = baseDeployConfig + `
[tasks.remote-status]
run = "true"
`
const baseDeployConfig = baseLocalTasks + `[tasks.deploy]
run = '''
printf '%s %s %s\n' "$PFLY_BRANCH" "$PFLY_REVISION" "$PFLY_ENVIRONMENT" >> "$SHARE_LOG"
case "$SHARE_MODE" in
  provision|failed) echo "$SHARE_MODE failed DASH_API_TOKEN=secret-example" >&2; exit 1 ;;
  invalid) echo 'invalid response with secret-example'; exit 0 ;;
esac
printf '{"url":"https://%s.example.org","environment":"preview","branch":"%s"}\n' "$PFLY_BRANCH" "$PFLY_BRANCH"
'''
`

type shareFixture struct {
	t                    *testing.T
	env                  []string
	dir, bare, log, base string
}

func newShareFixture(t *testing.T, branch string) *shareFixture {
	t.Helper()
	requireRealGitAndMise(t)
	root := t.TempDir()
	f := &shareFixture{t: t, dir: filepath.Join(root, "site"), log: filepath.Join(root, "deploys")}
	f.env = execx.MergeEnv(isolatedToolEnv(t, t.TempDir()), "SHARE_LOG="+f.log, "SHARE_MODE=")
	f.bare = createBareFixtureRepo(t, f.env, "site", shareConfig)
	runGitOrFail(t, f.env, root, "clone", f.bare, f.dir)
	f.base = f.git("rev-parse", "HEAD")
	if branch != "main" {
		f.git("switch", "-c", branch)
	}
	if err := os.Mkdir(filepath.Join(f.dir, "nested"), 0755); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *shareFixture) git(args ...string) string {
	f.t.Helper()
	return runGitOrFail(f.t, f.env, f.dir, args...)
}

func (f *shareFixture) write(path, contents string) {
	f.t.Helper()
	if !filepath.IsAbs(path) {
		path = filepath.Join(f.dir, path)
	}
	if err := os.WriteFile(path, []byte(contents), 0700); err != nil {
		f.t.Fatal(err)
	}
}

func (f *shareFixture) run(args ...string) (int, string, string) {
	f.t.Helper()
	browser := &spyBrowser{}
	app, out, diag := newIsolatedApp(f.env, filepath.Dir(f.dir), browser, &spyAuthService{})
	code := ExecuteCommand(NewRootCommand(app), app, append([]string{"share", "--dir", "site/nested"}, args...))
	if len(browser.urls) != 0 || strings.Contains(out.String()+diag.String(), "secret-example") {
		f.t.Fatalf("unexpected browser or secret: %v %s %s", browser.urls, out, diag)
	}
	return code, out.String(), diag.String()
}

func (f *shareFixture) report(wantError string, args ...string) deploymentReport {
	f.t.Helper()
	code, out, diag := f.run(append([]string{"--json", "--verbose"}, args...)...)
	var got struct {
		OK      bool
		Command string
		deploymentReport
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.Command != "share" || got.OK != (code == 0) ||
		got.OK != (wantError == "") || got.OK != (got.Error == nil) || got.Error != nil && got.Error.Code != wantError ||
		!strings.Contains(out, "\"live_website_changed\"") {
		f.t.Fatalf("expected %q, got %d %s %s", wantError, code, out, diag)
	}
	return got.deploymentReport
}

func TestShareGenericProviderOnManagedGitHost(t *testing.T) {
	repo := newShareFixture(t, "draft")
	f := &hostingFixture{shareFixture: repo, website: repo.bare}
	code, out, diag := f.invoke("share", "--json")
	if code != 0 || f.tokens != 0 || strings.Contains(out, "https_ready") || !strings.Contains(out, "https://draft.example.org") || runGitOrFail(t, f.env, f.website, "rev-parse", "draft") != f.base {
		t.Fatalf("unexpected managed behavior: %s %s", out, diag)
	}
}

func (f *deployFixture) requireProvision() *bool {
	created := false
	f.serve = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == externalPath+"previews/client" {
			if r.Method == "GET" && !created {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"version":1,"error":{"code":"preview_not_found"}}`)
				return
			}
			if r.Method == "POST" {
				if created || runGitOrFail(f.t, f.env, f.website, "rev-parse", "main") != f.git("rev-parse", "HEAD") {
					f.t.Fatal("duplicate or premature provisioning")
				}
				created = true
			}
		}
		f.handle(w, r)
	}
	return &created
}

func TestShareNamedPreview(t *testing.T) {
	f := newDeployFixture(t, "main")
	f.website = f.addFallback()
	f.git("branch", "--set-upstream-to=origin/main", "main")
	created := f.requireProvision()
	for _, text := range []string{"First", "Second", "New design"} {
		if text == "New design" {
			f.git("switch", "-c", "v2")
		}
		f.write("index.html", text)
		code, got := f.command("share", "--name", "client")
		if !*created || code != 0 || got.URL != f.preview.URL || !got.CommitCreated || got.LiveWebsiteChanged == nil || *got.LiveWebsiteChanged || f.built != text || f.recorded.SourceBranch != f.git("branch", "--show-current") || runGitOrFail(t, f.env, f.bare, "show-ref") != f.base+" refs/heads/main" || f.git("rev-parse", "--abbrev-ref", "main@{upstream}") != "origin/main" {
			t.Fatalf("share: %+v %+v %q", got, got.Error, f.built)
		}
		if (got.HTTPSReady != nil) != (text == "First") || got.HTTPSReady != nil && !*got.HTTPSReady || f.edge.requests.Load() != 1 {
			t.Fatalf("unexpected HTTPS check for %s: %+v", text, got)
		}
		if selected := f.status("--name", "client").SharedPreview; selected == nil || selected.URL != f.preview.URL || selected.Branch != "p-client" || selected.UploadID != got.UploadID {
			t.Fatalf("unexpected selection %+v", selected)
		}
	}
	f.git("tag", "-a", "earlier", "-m", "earlier", "main^")
	f.git("switch", "--detach", "refs/tags/earlier")
	refs := runGitOrFail(t, f.env, f.website, "show-ref")
	if code, got := f.command("share", "--name", "client"); code != 0 || f.built != "First" || f.recorded.SourceBranch != "" || got.URL != f.preview.URL || runGitOrFail(t, f.env, f.website, "show-ref") != refs {
		t.Fatalf("detached preview %+v %+v", got, got.Error)
	}
	f.git("switch", "v2")
	f.preview.Name, f.preview.Branch, f.preview.URL = "v2", "v2", "https://site-v2.example.org"
	if code, got := f.command("share"); code != 0 || got.URL != f.preview.URL {
		t.Fatalf("v2 default %+v %+v", got, got.Error)
	}
	f.git("switch", "main")
	f.preview.Name, f.preview.Branch, f.preview.URL = "main", "preview-main", "https://site-main.example.org"
	if code, got := f.command("share"); code != 0 || got.URL != f.preview.URL || *got.LiveWebsiteChanged || f.built != "Second" {
		t.Fatalf("main default %+v %+v", got, got.Error)
	}
}

func TestShareUnsafePreview(t *testing.T) {
	for _, mode := range []string{"unsafe", "long", "unnamed", "dirty detached", "missing proof", "collision", "disabled", "invalid", "--tag", "--commit", "--branch"} {
		t.Run(mode, func(t *testing.T) {
			f := newDeployFixture(t, "feature/header")
			args := []string{"share", "--json"}
			switch mode {
			case "long":
				f.git("switch", "-c", strings.Repeat("b", 64))
			case "unnamed":
				f.git("switch", "--detach")
			case "missing proof", "dirty detached":
				f.git("switch", "--detach")
				args = append(args, "--name", "client")
			case "collision", "disabled":
				args = append(args, "--name", "client")
				f.serve = func(w http.ResponseWriter, r *http.Request) {
					if r.Method != "GET" {
						t.Fatal("created unavailable preview")
					}
					w.WriteHeader(http.StatusConflict)
				}
			case "invalid":
				args = append(args, "--name", "Mixed Case")
			case "unsafe":
			default:
				args = append(args, mode, "v2")
			}
			if mode != "unnamed" && mode != "missing proof" {
				f.write("new", "not saved")
			}
			rev := f.git("rev-parse", "HEAD")
			if code, out, _ := f.invoke(args...); code == 0 || f.git("rev-parse", "HEAD") != rev || len(f.phases) != 0 || runGitOrFail(t, f.env, f.website, "show-ref") != f.base+" refs/heads/main" {
				t.Fatalf("unsafe share: %s", out)
			}
		})
	}
}

func TestShareStaleGeneration(t *testing.T) {
	f := newDeployFixture(t, "draft")
	f.serve = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == externalPath+"selection" {
			f.preview.Generation++
		}
		f.handle(w, r)
	}
	if code, got := f.command("share", "--name", "client"); code == 0 || got.Error.Code != "destination_changed" || len(f.phases) != 0 {
		t.Fatalf("overwrote concurrent share %+v %+v", got, got.Error)
	}
}

func TestShareJSONErrors(t *testing.T) {
	for _, tc := range []struct{ code, message, details string }{
		{"mise_tasks_failed", "Could not inspect website tasks.", "Ask the developer to add a deployment task to the website configuration."},
		{"push_rejected", "Your online changes were rejected.", ""},
		{"deploy_unverified", "The deployment task did not return one JSON object.", ""},
	} {
		t.Run(tc.code, func(t *testing.T) {
			t.Parallel()
			f := newShareFixture(t, "preview")
			switch tc.code {
			case "mise_tasks_failed":
				f.write("mise.toml", "[tools]\n")
			case "push_rejected":
				f.write(filepath.Join(f.bare, "hooks/pre-receive"), "#!/bin/sh\nexit 1\n")
			case "deploy_unverified":
				f.env = execx.MergeEnv(f.env, "SHARE_MODE=invalid")
			}
			code, out, diag := f.run("--json")
			if code != 1 {
				t.Fatalf("exit %d: %s %s", code, out, diag)
			}
			assertJSONError(t, out, "share", tc.code, tc.message, tc.details)
		})
	}
}

func TestShareFirstSave(t *testing.T) {
	t.Parallel()
	f := newShareFixture(t, "preview")
	f.write(".gitignore", "ignored\n")
	f.write("ignored", "private")
	f.write("nested/added", "second")
	if err := os.Remove(filepath.Join(f.dir, "index.html")); err != nil {
		t.Fatal(err)
	}
	got := f.report("", "-m", "New home page")
	if !got.CommitCreated || got.Branch != "preview" || got.WorkspaceBranch != "preview" || got.Revision != f.git("rev-parse", "HEAD") ||
		got.Push != gitx.PushUpdated || got.Deploy != "succeeded" || got.LiveWebsiteChanged == nil || *got.LiveWebsiteChanged ||
		got.URL != "https://preview.example.org" {
		t.Fatalf("unexpected first share: %+v", got)
	}
	if f.git("status", "--porcelain") != "" || f.git("log", "-1", "--format=%s") != "New home page" ||
		f.git("ls-tree", "-r", "--name-only", "HEAD") != ".gitignore\nmise.toml\nnested/added" ||
		f.git("show", "HEAD:nested/added") != "second" || f.git("for-each-ref", "--format=%(upstream)", "refs/heads/preview") != "" ||
		f.git("rev-parse", "main") != f.base ||
		runGitOrFail(t, f.env, f.bare, "show-ref") != f.base+" refs/heads/main\n"+got.Revision+" refs/heads/preview" {
		t.Fatal("unexpected saved contents, tracking or refs")
	}
}

func TestShareCleanNamedVersion(t *testing.T) {
	t.Parallel()
	f := newShareFixture(t, "draft")
	f.env = execx.MergeEnv(f.env, "GIT_AUTHOR_NAME=")
	code, out, diag := f.run()
	if code != 0 || diag != "" || !strings.Contains(out, "https://draft.example.org") ||
		!strings.Contains(out, "Your Live Website has not changed.") || f.git("for-each-ref", "--format=%(upstream)", "refs/heads/draft") != "" ||
		runGitOrFail(t, f.env, f.bare, "show-ref") != f.base+" refs/heads/draft\n"+f.base+" refs/heads/main" {
		t.Fatalf("clean first share: %d %s %s", code, out, diag)
	}
	assertNoGitOrMiseJargon(t, out)
	log, err := os.ReadFile(f.log)
	if err != nil || string(log) != "draft "+f.base+" preview\n" {
		t.Fatalf("unexpected deployment: %s %v", log, err)
	}
}

func TestSharePreflight(t *testing.T) {
	for _, tc := range []struct{ mode, want string }{
		{"main", gitx.CodeInvalidBranchName}, {"detached", gitx.CodeDetachedHead}, {"missing task", misex.CodeMiseTasksFailed},
		{"identity", gitx.CodeIdentityMissing}, {"message", "invalid_message"}, {"timeout", "invalid_timeout"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			f := newShareFixture(t, "preview")
			var args []string
			switch tc.mode {
			case "main":
				f.git("switch", "main")
			case "detached":
				f.git("switch", "--detach")
			case "missing task":
				f.write("mise.toml", "[tools]\n")
			case "identity":
				f.env = execx.MergeEnv(f.env, "GIT_AUTHOR_NAME=")
			case "message":
				args = []string{"--message", " "}
			case "timeout":
				args = []string{"--timeout", "0s"}
			}
			f.write("new-file", "draft")
			got := f.report(tc.want, args...)
			if got.CommitCreated || got.Push != "not_attempted" || got.Deploy != "not_attempted" ||
				f.git("diff", "--cached", "--name-only") != "" || f.git("rev-parse", "HEAD") != f.base ||
				runGitOrFail(t, f.env, f.bare, "show-ref") != f.base+" refs/heads/main" {
				t.Fatalf("unexpected side effect: %+v", got)
			}
		})
	}
}

func TestSharePushAndDeployGuards(t *testing.T) {
	for _, tc := range []struct{ mode, want, push string }{
		{"denied", gitx.CodeAccessDenied, gitx.PushRejected},
		{"diverged", gitx.CodeSyncRequired, gitx.PushRejected},
		{"remote race", gitx.CodeSyncRequired, gitx.PushUnknown},
		{"local edit", gitx.CodeDirtyWorktree, gitx.PushUnknown},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			f := newShareFixture(t, "preview")
			switch tc.mode {
			case "denied":
				f.write(filepath.Join(f.bare, "hooks/pre-receive"), "#!/bin/sh\necho 'permission denied password=secret-example' >&2\nexit 1\n")
			case "diverged":
				other := filepath.Join(t.TempDir(), "other")
				runGitOrFail(t, f.env, f.dir, "clone", f.bare, other)
				runGitOrFail(t, f.env, other, "commit", "--allow-empty", "-m", "other editor")
				runGitOrFail(t, f.env, other, "push", "origin", "HEAD:refs/heads/preview")
			case "remote race":
				f.write(filepath.Join(f.bare, "hooks/post-receive"), "#!/bin/sh\ngit update-ref refs/heads/preview refs/heads/main\n")
			case "local edit":
				f.write(".git/hooks/pre-push", "#!/bin/sh\necho new > later-edit\n")
			}
			f.write("edit", "private draft")
			got := f.report(tc.want)
			if !got.CommitCreated || got.Push != tc.push || got.Deploy != "not_attempted" || got.LiveWebsiteChanged == nil ||
				*got.LiveWebsiteChanged || got.URL != "" || got.Recovery == "" || got.Revision != f.git("rev-parse", "HEAD") ||
				f.git("rev-parse", "main") != f.base || runGitOrFail(t, f.env, f.bare, "rev-parse", "main") != f.base {
				t.Fatalf("unexpected result: %+v", got)
			}
			if _, err := os.Stat(f.log); !os.IsNotExist(err) {
				t.Fatalf("unexpected deployment log: %v", err)
			}
		})
	}
}

func TestShareDeployRetry(t *testing.T) {
	t.Parallel()
	f := newShareFixture(t, "preview")
	f.write("edit", "draft")
	var revision string
	for _, tc := range []struct{ mode, want, push, deploy string }{
		{"provision", misex.CodeDeployFailed, gitx.PushUpdated, "failed"},
		{"invalid", misex.CodeDeployUnverified, gitx.PushUpToDate, "unverified"},
		{"failed", misex.CodeDeployFailed, gitx.PushUpToDate, "failed"},
		{"", "", gitx.PushUpToDate, "succeeded"},
	} {
		f.env = execx.MergeEnv(f.env, "SHARE_MODE="+tc.mode)
		got := f.report(tc.want)
		if tc.want != "" {
			checkDeployFailure(t, tc.mode, got)
		}
		if got.CommitCreated != (revision == "") || got.Push != tc.push || got.Deploy != tc.deploy ||
			got.Revision != f.git("rev-parse", "HEAD") || got.Revision != runGitOrFail(t, f.env, f.bare, "rev-parse", "preview") ||
			revision != "" && got.Revision != revision || f.git("log", "-1", "--format=%s") != "Update website" ||
			tc.want == "" && (got.LiveWebsiteChanged == nil || *got.LiveWebsiteChanged || got.URL != "https://preview.example.org") {
			t.Fatalf("unexpected result after %s: %+v", tc.mode, got)
		}
		revision = got.Revision
	}
	log, err := os.ReadFile(f.log)
	if err != nil || string(log) != strings.Repeat("preview "+revision+" preview\n", 4) || f.git("rev-parse", "HEAD^") != f.base {
		t.Fatalf("unexpected deployment attempts: %s %v", log, err)
	}
}

func checkDeployFailure(t *testing.T, mode string, got deploymentReport) {
	t.Helper()
	message := "The deployment task failed."
	switch mode {
	case "invalid":
		message = "The deployment task did not return one JSON object."
	case "wrong":
		message = "The published address did not match the reviewed Live Website."
	}
	if got.LiveWebsiteChanged != nil || got.URL != "" || got.Recovery != statusRecovery || got.Error.Message != message || got.Error.Details != "" {
		t.Fatalf("%s: unexpected report %+v, error %+v", mode, got, got.Error)
	}
}

func TestShareHumanFailure(t *testing.T) {
	t.Parallel()
	f := newShareFixture(t, "preview")
	f.write("edit", "draft")
	for _, tc := range []struct{ mode, progress, message string }{
		{"failed", "✓ Saved your website revision.\n✓ Saved your changes online.\n", "Could not update your Shared Preview."},
		{"invalid", "✓ Your changes are already online.\n", "Could not confirm whether your Shared Preview was updated."},
	} {
		f.env = execx.MergeEnv(f.env, "SHARE_MODE="+tc.mode)
		code, out, diag := f.run()
		if code != 1 || out != tc.progress || !strings.HasSuffix(diag, "Error: "+tc.message+"\n"+statusRecovery+"\n") ||
			strings.Count(diag, "Error: ") != 1 || strings.Contains(diag, "https://") || f.git("rev-parse", "HEAD^") != f.base {
			t.Fatalf("unexpected human failure: %d %s %s", code, out, diag)
		}
		assertNoGitOrMiseJargon(t, out+diag)
	}
}
