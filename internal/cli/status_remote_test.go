package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

const (
	statusUpload        = "da69c16d-5877-4531-842c-275bd05667a3"
	statusOperation     = "2bc48fe4-a1a1-48fc-9267-b93fa7268d31"
	statusRequest       = "task-token --json https://team.r2ware.dev " + `{"task":"remote-status","repository_path":"/git/site.git"}` + "\n"
	statusUploadRequest = "task-token --json https://team.r2ware.dev " + `{"task":"remote-status","repository_path":"/git/site.git","upload_id":"` + statusUpload + `"}` + "\n"
)

const statusManagedConfig = `[env]
PFLY_REPOSITORY = "https://team.r2ware.dev/git/site.git"

[tasks.preview]
run = '''
set -e
test -z "$PFLY_API_TOKEN$PFLY_BRANCH$PFLY_UPLOAD_ID$PFLY_API_ORIGIN$PFLY_SITE"
echo '{"url":"LOCAL_URL"}'
'''
[tasks.local-status]
run = '''
set -e
test -z "$PFLY_API_TOKEN$PFLY_BRANCH$PFLY_UPLOAD_ID$PFLY_API_ORIGIN$PFLY_SITE"
test -z "$DASH_API_TOKEN$TAKEOFF_API_TOKEN$OTHER_HOST_TOKEN$R2WARE_PUBLISH_INTENT"
echo '{"running":true,"url":"LOCAL_URL"}'
'''
[tasks.remote-status]
run = '''
set -e
echo "${PFLY_BRANCH-absent} ${PFLY_UPLOAD_ID-absent}" >> "$HOME/checks"
test "$PFLY_API_ORIGIN" = https://team.r2ware.dev
test "$PFLY_SITE" = site
test "$PFLY_API_TOKEN" = "private-read-$(grep -c task-token "$HOME/requests")"
test -z "$PFLY_GRANT_ID$PFLY_REVISION$PFLY_TARGET_URL$PFLY_ENVIRONMENT$PFLY_CDN_URL"
test -z "$DASH_API_TOKEN$TAKEOFF_API_TOKEN$OTHER_HOST_TOKEN$R2WARE_PUBLISH_INTENT"
echo "$PFLY_API_TOKEN" >&2
printf '{"shared_preview":{"branch":"%s","url":"https://preview.test","deployed":true,"state":"ready"},"live_website":{"branch":"main","url":"https://site.test","deployed":false,"state":"ready"}' "${PFLY_BRANCH:-preview}"
if test -n "$PFLY_UPLOAD_ID" && test -f "$HOME/evidence"; then
  printf ',"outcome":'
  cat "$HOME/evidence"
fi
echo '}'
'''
[tasks.deploy-prepare]
run = 'touch "$HOME/deployed"'
[tasks.deploy-build]
run = 'touch "$HOME/deployed"'
[tasks.deploy-upload]
run = 'touch "$HOME/deployed"'
[tasks.deploy-finalize]
run = 'touch "$HOME/deployed"'
`

const readHelper = `#!/bin/sh
set -eu
printf '%s %s\n' "$*" "$(cat)" >> "$HOME/requests"
test "$1" = task-token
test "$R2WARE_GIT_NO_BROWSER" = 1
test "$GIT_TERMINAL_PROMPT" = 0
test -z "${PFLY_API_TOKEN-}${DASH_API_TOKEN-}${TAKEOFF_API_TOKEN-}${R2WARE_PUBLISH_INTENT-}"
if test -f "$HOME/signed-out"; then
  echo "r2ware: not signed in" >&2
  exit 1
fi
if test -f "$HOME/change"; then
  sh "$HOME/change"
fi
printf '{"token":"private-read-%s","grant_id":"dc70507a-531d-4c75-ac29-da21e04ab0db","expires_at":%d}' "$(grep -c task-token "$HOME/requests")" "$(($(date +%s)+29))"
`

type statusWorkspace struct {
	t          *testing.T
	home, repo string
	env        []string
}

func (w statusWorkspace) write(name, data string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.home, name), []byte(data), 0700); err != nil {
		w.t.Fatal(err)
	}
}

func (w statusWorkspace) checkFile(name, want string) {
	w.t.Helper()
	got, err := os.ReadFile(filepath.Join(w.home, name))
	if want == "" && os.IsNotExist(err) {
		return
	}
	if err != nil || want == "" || string(got) != want {
		w.t.Fatalf("%s: got %q %v, want %q", name, got, err, want)
	}
}

func managedStatusWorkspace(t *testing.T, localURL string) statusWorkspace {
	t.Helper()
	requireRealGitAndMise(t)
	w := statusWorkspace{t: t, home: t.TempDir()}
	w.env = execx.MergeEnv(isolatedToolEnv(t, w.home), "PATH="+w.home+":"+os.Getenv("PATH"),
		"DASH_API_TOKEN=private-ambient", "TAKEOFF_API_TOKEN=private-ambient", "OTHER_HOST_TOKEN=private-ambient",
		"PFLY_API_TOKEN=private-ambient", "R2WARE_PUBLISH_INTENT=private-ambient", "PFLY_GRANT_ID=private-ambient",
		"PFLY_BRANCH=inherited", "PFLY_UPLOAD_ID=inherited", "PFLY_SITE=inherited")
	w.write("git-credential-r2ware", readHelper)
	// No service is contacted. Doctor alone should read the advertised main tip.
	git, _ := exec.LookPath("git")
	w.write("git", `#!/bin/sh
if test "$1" = ls-remote; then
  echo "$*" >> "$HOME/probes"
  printf '1111111111111111111111111111111111111111\trefs/heads/main\n'
  exit 0
fi
exec "`+git+`" "$@"
`)
	w.repo = createLocalFixtureRepo(t, w.env, strings.ReplaceAll(statusManagedConfig, "LOCAL_URL", localURL))
	runGitOrFail(t, w.env, w.repo, "remote", "add", "origin", "https://team.r2ware.dev/git/site.git")
	runGitOrFail(t, w.env, w.repo, "update-ref", "refs/remotes/origin/main", "HEAD")
	runGitOrFail(t, w.env, w.repo, "switch", "-c", "design")
	if err := misex.New(misex.Options{Env: w.env}).TrustRoot(t.Context(), w.repo); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.checkFile("deployed", "") })
	return w
}

func TestManagedStatusAndOriginalOutcome(t *testing.T) {
	w := managedStatusWorkspace(t, "http://localhost:4000")
	got := readStatus(t, w.repo, w.env, "--verbose")
	if got.Partial || got.Outcome != nil || got.SharedPreview == nil || got.SharedPreview.Branch != "design" {
		t.Fatalf("expected custom preview status only: %+v", got)
	}
	w.write("evidence", `{"upload_id":"`+statusUpload+`","operation_id":"`+statusOperation+`","branch":"main","state":"committed","result":"succeeded"}`)
	got = readStatus(t, w.repo, w.env, "--upload", statusUpload)
	o := got.Outcome
	if got.Partial || o == nil || o.UploadID != statusUpload || o.Branch != "main" || o.OperationID == nil || *o.OperationID != statusOperation ||
		o.Result != "succeeded" || got.SharedPreview.Branch != "design" || *got.LiveWebsite.Deployed {
		t.Fatalf("outcome lost or confused with current status: %+v %+v", got, o)
	}
	code, out, diag := runStatus(t, w.repo, w.env, "--upload", statusUpload)
	if code != 0 || diag != "" || !strings.Contains(out, "Live Website: main (not published)") ||
		!strings.Contains(out, "Original upload "+statusUpload+": succeeded (committed)") ||
		!strings.Contains(out, "Original version: main") || !strings.Contains(out, "Operation: "+statusOperation) {
		t.Fatalf("unexpected output: %d %s %s", code, out, diag)
	}
	runGitOrFail(t, w.env, w.repo, "switch", "--detach")
	got = readStatus(t, w.repo, w.env)
	if got.Partial || got.Git.Branch != nil || got.SharedPreview.Branch != "preview" || got.Outcome != nil {
		t.Fatalf("detached status: %+v", got)
	}
	w.checkFile("requests", statusRequest+statusUploadRequest+statusUploadRequest+statusRequest)
	w.checkFile("checks", "design absent\ndesign "+statusUpload+"\ndesign "+statusUpload+"\nabsent absent\n")
	w.checkFile("probes", "")
}

func TestStatusUnknownOutcome(t *testing.T) {
	w := managedStatusWorkspace(t, "http://localhost:4000")
	for _, evidence := range []string{
		"",
		`{"upload_id":"` + statusOperation + `","operation_id":"` + statusUpload + `","branch":"main","state":"committed","result":"succeeded"}`,
		`{"upload_id":"` + statusUpload + `","operation_id":null,"branch":"main","state":"unknown","result":"unknown"}`,
	} {
		if evidence != "" {
			w.write("evidence", evidence)
		}
		got := readStatus(t, w.repo, w.env, "--upload", statusUpload)
		o := got.Outcome
		if !got.Partial || o == nil || o.UploadID != statusUpload || o.OperationID != nil || o.State != "unknown" || o.Result != "unknown" ||
			got.LocalPreview == nil || got.SharedPreview == nil || !*got.SharedPreview.Deployed || len(got.Warnings) != 1 || got.Warnings[0].Code != "outcome_unknown" {
			t.Fatalf("unsafe or missing unknown result: %+v %+v", got, o)
		}
	}
	w.checkFile("requests", strings.Repeat(statusUploadRequest, 3))
}

func TestStatusInvalidUpload(t *testing.T) {
	w := managedStatusWorkspace(t, "http://localhost:4000")
	for _, id := range []string{"", "invalid", strings.ToUpper(statusUpload), strings.Replace(statusUpload, "-4", "-3", 1), statusUpload + " "} {
		code, out, _ := runStatus(t, w.repo, w.env, "--json", "--upload="+id)
		if code == 0 || !strings.Contains(out, "invalid_upload_id") {
			t.Fatalf("accepted invalid selector: %s", out)
		}
	}
	w.checkFile("requests", "")
	w.checkFile("checks", "")
	repo, env := statusFixture(t)
	code, out, _ := runStatus(t, repo, env, "--json", "--upload", statusUpload)
	if code == 0 || !strings.Contains(out, "upload_unsupported") {
		t.Fatalf("generic provider accepted selector: %s", out)
	}
}

func TestStatusRejectsUnverifiedAccess(t *testing.T) {
	for _, tc := range []struct {
		scenario, code string
		request        bool
	}{
		{"signed out", "task_signed_out", true},
		{"ssh", gitx.CodePushDestination, false},
		{"mismatched", gitx.CodePushDestination, false},
		{"push URL changed", gitx.CodePushDestination, true},
		{"contract changed", misex.CodeStatusFailed, true},
		{"branch changed", gitx.CodeWorkspaceChanged, true},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			w := managedStatusWorkspace(t, "http://localhost:4000")
			switch tc.scenario {
			case "signed out":
				w.write("signed-out", "")
			case "ssh":
				runGitOrFail(t, w.env, w.repo, "remote", "set-url", "origin", "git@src.r2ware.dev:reid/site.git")
			case "mismatched":
				runGitOrFail(t, w.env, w.repo, "remote", "set-url", "origin", "https://team.r2ware.dev/git/other.git")
			case "push URL changed":
				w.write("change", "git -C '"+w.repo+"' remote set-url --push origin https://team.r2ware.dev/git/other.git")
			case "contract changed":
				w.write("change", "echo '# changed during exchange' >> '"+w.repo+"/mise.toml'")
			case "branch changed":
				w.write("change", "git -C '"+w.repo+"' switch -c other")
			}
			got := readStatus(t, w.repo, w.env, "--upload", statusUpload, "--verbose")
			if !got.Partial || got.LocalPreview == nil || got.LiveWebsite != nil || got.Outcome == nil || got.Outcome.Result != "unknown" ||
				len(got.Warnings) != 2 || got.Warnings[0].Code != tc.code {
				t.Fatalf("did not preserve partial result: %+v", got)
			}
			w.checkFile("checks", "")
			if tc.request {
				w.checkFile("requests", statusUploadRequest)
			} else {
				w.checkFile("requests", "")
			}
		})
	}
}

func TestStatusManagedFallback(t *testing.T) {
	w := managedStatusWorkspace(t, "http://localhost:4000")
	git := func(args ...string) string { return runGitOrFail(t, w.env, w.repo, args...) }
	git("remote", "rename", "origin", "pfly")
	git("remote", "add", "origin", "https://forge.example.org/team/site.git")
	git("update-ref", "refs/remotes/origin/design", "HEAD")
	got := readStatus(t, w.repo, w.env)
	if got.Partial || got.Git.Remote != "pfly" || got.Git.ComparisonRef == nil || *got.Git.ComparisonRef != "pfly/main" ||
		got.Git.UpstreamExists || got.LiveWebsite == nil {
		t.Fatalf("wrong remote status: %+v", got)
	}
	w.write("change", "git -C '"+w.repo+"' remote set-url --push pfly https://team.r2ware.dev/git/other.git")
	got = readStatus(t, w.repo, w.env, "--upload", statusUpload)
	if !got.Partial || got.LocalPreview == nil || got.LiveWebsite != nil || len(got.Warnings) != 2 ||
		!strings.Contains(got.Warnings[0].Message, "pfly") || got.Warnings[1].Code != "outcome_unknown" {
		t.Fatalf("credential helper changed the destination: %+v", got)
	}
	w.checkFile("requests", statusRequest+statusUploadRequest)
	w.checkFile("checks", "design absent\n")
	w.checkFile("probes", "")
}

func TestUnmanagedGitChecksWithoutWebsiteTasks(t *testing.T) {
	f := newShareFixture(t, "draft")
	f.write("mise.toml", "[tools]\n")
	f.addFallback()
	got := readStatus(t, f.dir, f.env)
	if !got.Partial || got.Git.Remote != "origin" || got.Git.ComparisonRef == nil || *got.Git.ComparisonRef != "origin/main" {
		t.Fatalf("missing unmanaged comparison: %+v", got)
	}
	app, out, _ := newIsolatedApp(f.env, f.dir, &spyBrowser{}, &spyAuthService{})
	code := ExecuteCommand(NewRootCommand(app), app, []string{"doctor", "--json"})
	var report doctorJSONOutput
	if code == 0 || json.Unmarshal(out.Bytes(), &report) != nil || len(report.Checks) != 4 ||
		!report.Checks[1].Passed || !strings.Contains(report.Checks[1].Message, "on origin") || report.Checks[3].Passed {
		t.Fatalf("expected main to pass and required tasks to fail: %s", out)
	}
}

func TestStatusUnresolvedRemote(t *testing.T) {
	for _, mode := range []string{"mismatched", "ambiguous", "invalid contract"} {
		t.Run(mode, func(t *testing.T) {
			w := managedStatusWorkspace(t, "http://localhost:4000")
			git := func(args ...string) string { return runGitOrFail(t, w.env, w.repo, args...) }
			switch mode {
			case "mismatched":
				git("remote", "set-url", "origin", "https://forge.example.org/team/site.git")
				git("remote", "add", "pfly", dashSite)
				git("remote", "set-url", "--push", "pfly", dashSite+"/other")
			case "ambiguous":
				git("remote", "add", "pfly", dashSite)
			case "invalid contract":
				if err := os.WriteFile(filepath.Join(w.repo, "mise.toml"), []byte("[env]\nPFLY_REPOSITORY = false\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			got := readStatus(t, w.repo, w.env, "--upload", statusUpload)
			if !got.Partial || got.Git.Remote != "" || got.Git.Revision != git("rev-parse", "HEAD") ||
				got.Git.Branch == nil || *got.Git.Branch != "design" || got.Git.ComparisonRef != nil || got.Git.Ahead != nil ||
				got.LiveWebsite != nil || got.Outcome == nil || got.Outcome.Result != "unknown" {
				t.Fatalf("expected local-only status: %+v", got)
			}
			if mode != "invalid contract" && (got.LocalPreview == nil || len(got.Warnings) != 2 || got.Warnings[0].Code != gitx.CodePushDestination) {
				t.Fatalf("missing local preview or destination warning: %+v", got)
			}
			w.checkFile("requests", "")
			w.checkFile("checks", "")
			w.checkFile("probes", "")
		})
	}
}

func TestManagedDoctorUsesResolvedRemote(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	w := managedStatusWorkspace(t, server.URL)
	runGitOrFail(t, w.env, w.repo, "remote", "add", "pfly", dashSite)
	run := func(want int) doctorJSONOutput {
		t.Helper()
		app, out, diag := newIsolatedApp(w.env, w.repo, &spyBrowser{}, &spyAuthService{})
		code := ExecuteCommand(NewRootCommand(app), app, []string{"doctor", "--json"})
		var report doctorJSONOutput
		if code != want || json.Unmarshal(out.Bytes(), &report) != nil || len(report.Checks) != 8 || report.Checks[1].Name != "remote_main" {
			t.Fatalf("unexpected doctor result: %d %s %s", code, out, diag)
		}
		return report
	}
	if check := run(1).Checks[1]; check.Passed || !strings.Contains(check.Hint, "Both origin and pfly") {
		t.Fatalf("missing ambiguity hint: %+v", check)
	}
	w.checkFile("probes", "")
	w.checkFile("requests", "")
	runGitOrFail(t, w.env, w.repo, "remote", "set-url", "origin", "https://forge.example.org/team/site.git")
	if check := run(0).Checks[1]; !check.Passed || !strings.Contains(check.Message, "on pfly") {
		t.Fatalf("wrong doctor remote: %+v", check)
	}
	w.checkFile("probes", "ls-remote --exit-code --heads pfly refs/heads/main\n")
	w.checkFile("requests", statusRequest)
}

func TestManagedDoctorChecksOnlyPreviewAndStatus(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	w := managedStatusWorkspace(t, server.URL)
	app, out, diag := newIsolatedApp(w.env, w.repo, &spyBrowser{}, &spyAuthService{})
	code := ExecuteCommand(NewRootCommand(app), app, []string{"doctor", "--json", "--verbose"})
	var report doctorJSONOutput
	if code != 0 || json.Unmarshal(out.Bytes(), &report) != nil || len(report.Checks) != 8 ||
		strings.Contains(out.String()+diag.String(), "private-") || report.LocalPreviewURL != server.URL {
		t.Fatalf("unexpected doctor result: %d %s %s", code, out, diag)
	}
	w.checkFile("requests", statusRequest)
	w.checkFile("checks", "design absent\n")
	w.checkFile("probes", "ls-remote --exit-code --heads origin refs/heads/main\n")
}
