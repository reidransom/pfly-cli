package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

// Route only network operations to a disposable bare Git server. Keep the
// configured website URL and its normal validation in the resulting clone.
type initTransport struct {
	execx.Runner
	repository, bare string
}

func (r initTransport) Run(ctx context.Context, spec execx.Spec) (execx.Result, error) {
	if slices.Contains(spec.Args, "ls-remote") || slices.Contains(spec.Args, "push") {
		spec.Args = append([]string{"-c", "url." + r.bare + ".insteadOf=" + r.repository}, spec.Args...)
	}
	return r.Runner.Run(ctx, spec)
}

func TestInitOnlyOnceAndPreviewBothStarters(t *testing.T) {
	requireRealGitAndMise(t)
	const origin = "https://test.r2ware.dev:8443"
	const repository = origin + "/git/sample-site.git"
	env := isolatedToolEnv(t, t.TempDir())
	parent := t.TempDir()
	bare := filepath.Join(parent, "website.git")
	runGitOrFail(t, env, parent, "init", "--bare", "--initial-branch=main", bare)
	auth := &spyAuthService{}
	initSite := func(dir string, wantSuccess bool) {
		t.Helper()
		app, stdout, stderr := newIsolatedApp(env, parent, &spyBrowser{}, auth)
		app.Runner = initTransport{app.Runner, repository, bare}
		code := ExecuteCommand(NewRootCommand(app), app, []string{"init", repository, "--dir", dir, "--json"})
		if (code == 0) != wantSuccess {
			t.Fatalf("init code %d: %s %s", code, stdout, stderr)
		}
		if wantSuccess {
			var result map[string]any
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result["workspace"] != dir || result["branch"] != "main" || result["live_website_changed"] != false {
				t.Fatalf("unexpected init result: %s", stdout)
			}
		}
	}
	target := filepath.Join(parent, "website")
	initSite(target, true)
	if len(auth.loginCalls) != 1 || auth.loginCalls[0].Origin != origin {
		t.Fatalf("unexpected sign-in: %+v", auth.loginCalls)
	}
	if got := runGitOrFail(t, env, bare, "for-each-ref", "--format=%(refname)"); got != "refs/heads/main\nrefs/heads/placeholder" {
		t.Fatalf("unexpected refs: %s", got)
	}
	if got := runGitOrFail(t, env, target, "status", "--porcelain"); got != "" {
		t.Fatalf("dirty starter: %s", got)
	}
	if got := runGitOrFail(t, env, target, "branch", "--show-current"); got != "main" {
		t.Fatalf("opened on %s", got)
	}
	before := runGitOrFail(t, env, bare, "show-ref")
	fresh := filepath.Join(parent, "clone")
	runGitOrFail(t, env, parent, "clone", bare, fresh)
	for _, branch := range []string{"main", "placeholder"} {
		if branch == "placeholder" {
			runGitOrFail(t, env, fresh, "switch", branch)
		}
		if got := runGitOrFail(t, env, fresh, "rev-list", "--count", "HEAD"); got != "1" {
			t.Fatalf("%s does not have independent history", branch)
		}
		contract, err := misex.ReadContract(fresh)
		if err != nil || contract.Repository != repository {
			t.Fatalf("%s: %+v, %v", branch, contract, err)
		}
		body, err := os.ReadFile(filepath.Join(fresh, "index.html"))
		marker := map[string]string{"main": "Welcome to your website", "placeholder": "Coming Soon"}[branch]
		if err != nil || !strings.Contains(string(body), marker) {
			t.Fatalf("%s homepage: %s %v", branch, body, err)
		}
	}
	index := filepath.Join(target, "index.html")
	if err := os.WriteFile(index, []byte("unfinished"), 0644); err != nil {
		t.Fatal(err)
	}
	initSite(target, false)
	initSite(filepath.Join(parent, "again"), false)
	if body, err := os.ReadFile(index); err != nil || string(body) != "unfinished" {
		t.Fatal("lost local edits")
	}
	if got := runGitOrFail(t, env, bare, "show-ref"); got != before {
		t.Fatalf("reinitialized website: %s", got)
	}
}
