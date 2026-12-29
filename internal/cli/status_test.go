package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
	"github.com/reidransom/pfly-cli/internal/output"
)

func TestOnlineSource(t *testing.T) {
	for ref, want := range map[string]string{
		"origin/main":        "online copy of main",
		"origin/draft":       "online copy of draft",
		"origin/pages/about": "online copy of pages/about",
		"pfly/main":          "online copy of main",
		"pfly/draft":         "online copy of draft",
		"pfly/pages/about":   "online copy of pages/about",
		"pfly/":              "pfly/",
		"other/main":         "other/main",
	} {
		if got := onlineSource(ref); got != want {
			t.Errorf("onlineSource(%q) = %q, want %q", ref, got, want)
		}
	}
}

func TestStatusNamesFallbackWithoutComparison(t *testing.T) {
	var out bytes.Buffer
	r := statusReport{Git: statusGit{Remote: gitx.FallbackRemote}}
	r.print(output.New(output.Options{Stdout: &out}))
	if !strings.Contains(out.String(), "Website remote: pfly\n") || strings.Contains(out.String(), "Compared with") {
		t.Fatal(out.String())
	}
}

func TestShortRevision(t *testing.T) {
	for revision, want := range map[string]string{
		"": "none", "abc": "abc", "1234567": "1234567",
		"1234567890abcdef1234567890abcdef12345678": "1234567",
	} {
		if got := shortRevision(revision); got != want {
			t.Errorf("shortRevision(%q) = %q, want %q", revision, got, want)
		}
	}
}

func TestHostedStatus(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		status       *misex.RemoteEnvironmentStatus
		shared, live string
	}{
		{&misex.RemoteEnvironmentStatus{Branch: "v", Deployed: &yes}, "v (shared)", "v (published)"},
		{&misex.RemoteEnvironmentStatus{Branch: "v", Deployed: &no}, "v (not shared)", "v (not published)"},
		{&misex.RemoteEnvironmentStatus{Branch: "v"}, "v (status unknown)", "v (status unknown)"},
		{&misex.RemoteEnvironmentStatus{Branch: "v", State: "degraded", Deployed: &no}, "v (status unknown)", "v (status unknown)"},
		{nil, "unavailable", "unavailable"},
	} {
		for action, want := range map[string]string{"shared": tc.shared, "published": tc.live} {
			if got := hostedStatus(tc.status, action); got != want {
				t.Errorf("hostedStatus(%+v, %q) = %q, want %q", tc.status, action, got, want)
			}
		}
	}
}

const statusConfig = `[tasks.local-status]
run = '''
test -f index.html
test "$MISE_TASK_RUN_AUTO_INSTALL" = false
test "$GIT_TERMINAL_PROMPT" = 0
test "$R2WARE_GIT_NO_BROWSER" = 1
case "$SCENARIO" in
  local|both) exit 1 ;;
  missing) exec pfly-missing-preview-tool ;;
  slow) sleep 10 ;;
esac
echo '{"running":true,"url":"http://localhost:4000"}'
'''

[tasks.remote-status]
run = '''
case "$SCENARIO" in
  remote|both) exit 1 ;;
  offline)
    echo "warning: remote status unavailable: $DASH_API_TOKEN" >&2
    echo '{"shared_preview":null,"live_website":null}' ;;
  degraded)
    echo '{"shared_preview":{"branch":"review","state":"ready"},"live_website":{"branch":"main","state":"degraded","deployed":false}}' ;;
  no_preview)
    echo '{"shared_preview":null,"live_website":{"branch":"main","url":"https://site.test","state":"ready","deployed":false}}' ;;
  *)
    echo '{"shared_preview":{"branch":"fallback","state":"ready","url":"https://preview.test","deployed":true,"deployed_at":"2026-06-01T12:00:00Z"},"live_website":{"branch":"main","url":"https://site.test","state":"ready","deployed":false}}' ;;
esac
'''

[tasks.deploy]
run = "touch deployed"
[tasks.preview]
run = "touch started"
`

func statusFixture(t *testing.T) (string, []string) {
	t.Helper()
	requireRealGitAndMise(t)
	env := execx.MergeEnv(isolatedToolEnv(t, t.TempDir()), "DASH_API_TOKEN=private-token", "SCENARIO=")
	repo := createLocalFixtureRepo(t, env, statusConfig)
	runGitOrFail(t, env, repo, "remote", "add", "origin", "https://user:private-password@Site.Test:443/git/blog.git")
	runGitOrFail(t, env, repo, "update-ref", "refs/remotes/origin/main", "HEAD")
	runGitOrFail(t, env, repo, "switch", "-c", "draft")
	if err := misex.New(misex.Options{Env: env}).TrustRoot(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	return repo, env
}

func runStatus(t *testing.T, cwd string, env []string, args ...string) (int, string, string) {
	t.Helper()
	opener, svc := &spyBrowser{}, &spyAuthService{}
	app, out, diag := newIsolatedApp(env, cwd, opener, svc)
	code := ExecuteCommand(NewRootCommand(app), app, append([]string{"status"}, args...))
	if len(opener.urls)+len(svc.loginCalls)+len(svc.logoutCalls) != 0 {
		t.Fatal("unexpected browser or authentication call")
	}
	if strings.Contains(out.String()+diag.String(), "private-") {
		t.Fatal("credentials leaked")
	}
	return code, out.String(), diag.String()
}

func readStatus(t *testing.T, cwd string, env []string, args ...string) statusReport {
	t.Helper()
	code, out, diag := runStatus(t, cwd, env, append([]string{"--json"}, args...)...)
	var got struct {
		OK      bool
		Command string
		statusReport
	}
	if code != 0 || json.Unmarshal([]byte(out), &got) != nil || !got.OK || got.Command != "status" || got.Warnings == nil {
		t.Fatalf("code %d, output %s, diagnostics %s", code, out, diag)
	}
	return got.statusReport
}

func TestStatusWorkspaceAndHosting(t *testing.T) {
	repo, env := statusFixture(t)
	home, _ := execx.EnvValue(env, "HOME")
	path, _ := auth.StorePath(home, "")
	store := auth.NewStore(path)
	stamp := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	if err := store.Upsert(auth.DefaultOrigin, auth.Account{UpdatedAt: stamp}); err != nil {
		t.Fatal(err)
	}
	if got := readStatus(t, repo, env); !got.Auth.UpdatedAt.IsZero() || got.Partial {
		t.Fatalf("unrelated account: %+v", got)
	}
	if err := store.Upsert("https://site.test", auth.Account{UpdatedAt: stamp, Name: "private-name"}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(repo, "pages"), 0755); err != nil {
		t.Fatal(err)
	}
	runGitOrFail(t, env, repo, "commit", "--allow-empty", "-m", "local revision")
	refs := runGitOrFail(t, env, repo, "show-ref")
	got := readStatus(t, filepath.Dir(repo), env, "--dir", "site/pages", "--verbose")
	g := got.Git
	if got.Partial || len(got.Warnings) != 0 || g.Dirty || *g.Branch != "draft" || g.Revision != runGitOrFail(t, env, repo, "rev-parse", "HEAD") ||
		g.UpstreamExists || g.ComparisonRef != nil || g.Ahead != nil || g.Behind != nil {
		t.Fatalf("unexpected snapshot %+v, warnings %+v", g, got.Warnings)
	}
	if !got.Auth.UpdatedAt.Equal(stamp) ||
		!got.LocalPreview.Running || got.LocalPreview.URL != "http://localhost:4000" ||
		got.SharedPreview.Branch != "fallback" || got.SharedPreview.URL != "https://preview.test" || !*got.SharedPreview.Deployed || got.SharedPreview.DeployedAt == "" ||
		got.LiveWebsite.Branch != "main" || got.LiveWebsite.URL != "https://site.test" || *got.LiveWebsite.Deployed {
		t.Fatalf("unexpected account or hosting: %+v", got)
	}
	code, out, diag := runStatus(t, repo, env)
	if code != 0 || diag != "" || !strings.Contains(out, "Saved revision: "+g.Revision[:7]+"\n") ||
		!strings.Contains(out, "No online copy of this working version is known.\n") || strings.Contains(out, "Compared with") ||
		!strings.Contains(out, "Shared Preview: fallback (shared) https://preview.test\nLive Website: main (not published) https://site.test\n") ||
		strings.Contains(out, g.Revision) || strings.Contains(out, "origin/") {
		t.Fatalf("unexpected human output: %s %s", out, diag)
	}
	assertNoGitOrMiseJargon(t, out)
	if code, verbose, diag := runStatus(t, repo, env, "--verbose"); code != 0 || verbose != out || strings.Count(diag, "Saved revision: "+g.Revision) != 1 {
		t.Fatalf("unexpected verbose output: %s %s", verbose, diag)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) || refs != runGitOrFail(t, env, repo, "show-ref") ||
		runGitOrFail(t, env, repo, "status", "--porcelain") != "" {
		t.Fatalf("account, refs or working tree changed: %v", err)
	}
	runGitOrFail(t, env, repo, "update-ref", "refs/remotes/origin/draft", "HEAD")
	got = readStatus(t, repo, env)
	code, out, diag = runStatus(t, repo, env)
	if !got.Git.UpstreamExists || *got.Git.ComparisonRef != "origin/draft" || *got.Git.Ahead != 0 || *got.Git.Behind != 0 ||
		code != 0 || diag != "" || !strings.Contains(out, "Compared with the last known online copy of draft: 0 ahead, 0 behind.\n") ||
		strings.Contains(out, "No online copy") {
		t.Fatalf("working version comparison: %+v %s %s", got.Git, out, diag)
	}
	if err := os.WriteFile(path, []byte("bad data"), 0600); err != nil {
		t.Fatal(err)
	}
	got = readStatus(t, repo, env)
	if !got.Partial || got.Warnings[0].Section != "auth" || !got.Auth.UpdatedAt.IsZero() || got.LiveWebsite == nil || got.LocalPreview == nil {
		t.Fatalf("invalid account: %+v", got)
	}
}

func TestStatusIndependentSections(t *testing.T) {
	repo, env := statusFixture(t)
	for _, tc := range []struct {
		scenario      string
		local, remote bool
		code          string
	}{
		{"local", false, true, "status_failed"},
		{"missing", false, true, "status_failed"},
		{"remote", true, false, "status_failed"},
		{"both", false, false, "status_failed"},
		{"slow", false, true, "status_timeout"},
		{"offline", true, false, "remote_warning"},
		{"degraded", true, true, "deployment_unknown"},
		{"no_preview", true, true, ""},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			e := execx.MergeEnv(env, "SCENARIO="+tc.scenario)
			got := readStatus(t, repo, e, "--timeout=1s")
			if (got.LocalPreview != nil) != tc.local || (got.LiveWebsite != nil) != tc.remote || got.Partial != (tc.code != "") ||
				(got.Partial && (len(got.Warnings) == 0 || got.Warnings[0].Code != tc.code)) {
				t.Fatalf("unexpected partial result: %+v", got)
			}
			switch tc.scenario {
			case "both":
				if len(got.Warnings) != 2 {
					t.Fatalf("warnings %+v", got.Warnings)
				}
			case "offline":
				code, out, diag := runStatus(t, repo, e)
				warning := "warning: remote status unavailable: " + output.RedactedPlaceholder
				if code != 0 || got.SharedPreview != nil || !strings.Contains(out, "Shared Preview: unavailable\nLive Website: unavailable\n") ||
					diag != warning+"\n" || !slices.Equal(got.Warnings, []statusWarning{{"remote", "remote_warning", warning}}) {
					t.Fatalf("offline status: %s %s %+v", out, diag, got.Warnings)
				}
			case "degraded":
				warnings := []statusWarning{
					{"shared_preview", "deployment_unknown", "Could not verify the deployment of Shared Preview."},
					{"live_website", "deployment_unknown", "Could not verify the deployment of Live Website."},
				}
				if got.SharedPreview.Deployed != nil || got.LiveWebsite.Deployed != nil || got.LiveWebsite.State != "degraded" || !slices.Equal(got.Warnings, warnings) {
					t.Fatalf("unverified deployments: %+v %+v %+v", got.SharedPreview, got.LiveWebsite, got.Warnings)
				}
				code, out, diag := runStatus(t, repo, e)
				if code != 0 || !strings.Contains(out, "Shared Preview: review (status unknown)\nLive Website: main (status unknown)\n") ||
					diag != "Warning: Could not verify the status of the Shared Preview.\nWarning: Could not verify whether the Live Website is published.\n" {
					t.Fatalf("unverified hosting: %s %s", out, diag)
				}
			case "no_preview":
				if got.SharedPreview != nil || *got.LiveWebsite.Deployed {
					t.Fatal("unexpected hosting status")
				}
			}
		})
	}
}

func TestStatusUnavailableToolsAndDetachedWorkspace(t *testing.T) {
	requireRealGitAndMise(t)
	home := t.TempDir()
	// Plain tool/task declarations no longer require trust in recent mise.
	// Use explicit config trust to exercise refusal and a later trusted read.
	env := execx.MergeEnv(isolatedToolEnv(t, home), "MISE_PARANOID=true", "MISE_YES=true", "MISE_TASK_RUN_AUTO_INSTALL=true")
	repo := createLocalFixtureRepo(t, env, "[tools]\nnode = '22.1.0'\n"+statusConfig)
	if err := os.WriteFile(filepath.Join(repo, "edit"), []byte("new"), 0644); err != nil {
		t.Fatal(err)
	}
	got := readStatus(t, repo, env)
	if !got.Partial || !got.Git.Dirty || got.Git.UpstreamExists || got.Git.Ahead != nil || got.Git.Behind != nil || got.Git.ComparisonRef != nil ||
		got.LocalPreview != nil || got.LiveWebsite != nil {
		t.Fatalf("untrusted workspace: %+v", got)
	}
	code, out, diag := runStatus(t, repo, env)
	if code != 0 || strings.Contains(out, "Compared with") || !strings.Contains(diag, "Warning: There is no known online revision to compare with your local work.") {
		t.Fatalf("missing comparison: %s %s", out, diag)
	}
	if entries, _ := os.ReadDir(filepath.Join(home, ".local/state/mise/trusted-configs")); len(entries) != 0 {
		t.Fatal("status granted trust")
	}
	if err := misex.New(misex.Options{Env: env}).TrustRoot(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	runGitOrFail(t, env, repo, "switch", "--detach")
	got = readStatus(t, repo, env)
	if got.Git.Branch != nil || got.Git.Revision == "" || got.LocalPreview == nil || got.LiveWebsite == nil {
		t.Fatalf("detached observation with a missing unused tool: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(home, ".local/share/mise/installs/node")); !os.IsNotExist(err) {
		t.Fatal("status attempted to install node")
	}
	bin := t.TempDir()
	git, _ := exec.LookPath("git")
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	got = readStatus(t, repo, execx.MergeEnv(env, "PATH="+bin))
	if !got.Partial || got.Git.Revision == "" || got.LocalPreview != nil || got.LiveWebsite != nil || len(got.Warnings) < 2 || got.Warnings[0].Code != "mise_missing" {
		t.Fatalf("missing task runner: %+v", got)
	}
}

func TestStatusFailures(t *testing.T) {
	env := isolatedToolEnv(t, t.TempDir())
	for _, tc := range []struct {
		args []string
		env  []string
		code string
	}{
		{nil, env, gitx.CodeNotGitRepo},
		{nil, execx.MergeEnv(env, "PATH="+t.TempDir()), "git_missing"},
		{[]string{"--timeout=0"}, env, "invalid_timeout"},
	} {
		code, out, diag := runStatus(t, t.TempDir(), tc.env, append([]string{"--json"}, tc.args...)...)
		var got output.ErrorEnvelope
		if code == 0 || json.Unmarshal([]byte(out), &got) != nil || got.OK || got.Command != "status" || got.Error.Code != tc.code {
			t.Fatalf("expected %s, got %d %s %s", tc.code, code, out, diag)
		}
	}
}
