package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

const (
	serviceOrigin   = "https://team.r2ware.dev"
	statusUpload    = "da69c16d-5877-4531-842c-275bd05667a3"
	statusOperation = "2bc48fe4-a1a1-48fc-9267-b93fa7268d31"
	managedConfig   = `[env]
PFLY_REPOSITORY = "https://team.r2ware.dev/git/site.git"
[tasks.preview]
run = '''echo '{"url":"http://localhost:4000"}' '''
[tasks.local-status]
run = '''echo '{"running":true,"url":"http://localhost:4000"}' '''
[tasks.deploy-build]
run = '''mkdir _site && cp index.html _site/'''
`
)

// Use real local Git refs and mise. Only the service boundary is substituted:
// advertise the bare repository's HTTPS identity, never route a push over HTTP.
type hostingFixture struct {
	execx.Runner
	*shareFixture
	website string
	site    string
	token   string
	tokens  int
	helper  func()
	serve   http.HandlerFunc
	takeoff func(execx.Spec) execx.Result

	readiness previewReadiness
}

func newHostingFixture(t *testing.T, branch string) *hostingFixture {
	return newHostingSite(t, branch, "site")
}

func newHostingSite(t *testing.T, branch, site string) *hostingFixture {
	f := newShareFixture(t, branch)
	f.write("mise.toml", strings.Replace(managedConfig, "/site.git", "/"+site+".git", 1))
	f.write("project.toml", "[takeoff.default]\nurl = \""+serviceOrigin+"\"\nsite = \""+site+"\"\ndirectory = \"./_site\"\ncdn_prefixes = []\n")
	f.git("add", ".")
	f.git("commit", "-m", "Configure hosting")
	if err := misex.New(misex.Options{Env: f.env}).TrustRoot(t.Context(), f.dir); err != nil {
		t.Fatal(err)
	}
	state, _ := execx.EnvValue(f.env, "XDG_STATE_HOME")
	path, _ := auth.StorePath("", state)
	if err := auth.NewStore(path).Upsert(serviceOrigin, auth.Account{Name: "Test User", Email: "test@example.com", UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	return &hostingFixture{shareFixture: f, website: f.bare, site: site}
}

func (f *hostingFixture) LookPath(name string) (string, error) {
	switch name {
	case "git-credential-r2ware", "takeoff":
		return "/usr/bin/" + name, nil
	}
	return f.Runner.LookPath(name)
}

func (f *hostingFixture) Run(ctx context.Context, s execx.Spec) (execx.Result, error) {
	env := strings.Join(execx.MergeEnv(s.Env, s.ExtraEnv...), "\n")
	if strings.Contains(strings.Join(s.Args, " "), "host_") {
		f.t.Fatal("credential in argv")
	}
	switch filepath.Base(s.Name) {
	case "git-credential-r2ware":
		if !slices.Contains(s.Args, "hosting-token") || !slices.Contains(s.Args, serviceOrigin) {
			f.t.Fatalf("unexpected helper command: %s", s.Args)
		}
		if f.helper != nil {
			f.helper()
		}
		f.tokens++
		f.token = fmt.Sprintf("host_%043d", f.tokens)
		return execx.Result{Stdout: fmt.Sprintf(`{"origin":%q,"token":%q,"name":"Test User","email":"test@example.com","expires_at":%d}`, serviceOrigin, f.token, time.Now().Add(time.Hour).Unix())}, nil
	case "takeoff":
		if f.takeoff == nil || f.token == "" || !strings.Contains(env, "="+f.token) {
			f.t.Fatalf("unexpected or unauthenticated transfer %s", s.Args)
		}
		return f.takeoff(s), nil
	}
	if strings.Contains(env, "host_0000") || slices.Contains(s.Args, "remote-status") {
		f.t.Fatal("unexpected remote task or credential leak")
	}
	res, err := f.Runner.Run(ctx, s)
	if err == nil && slices.Contains(s.Args, "get-url") && res.Stdout == f.website+"\n" {
		res.Stdout = serviceOrigin + "/git/" + firstNonEmpty(f.site, "site") + ".git\n"
	}
	return res, err
}

func (f *hostingFixture) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme+"://"+req.Host != serviceOrigin || f.token == "" || req.Header.Get("Authorization") != "Bearer "+f.token || req.Header.Get("X-Website-Protocol-Version") != "1" || f.serve == nil {
		f.t.Fatalf("unexpected hosting request %s", req.URL)
	}
	w := httptest.NewRecorder()
	w.Header().Set("Content-Type", "application/json")
	f.serve(w, req)
	return w.Result(), nil
}

func (f *hostingFixture) invoke(args ...string) (int, string, string) {
	f.t.Helper()
	browser, svc := &spyBrowser{}, &spyAuthService{}
	app, out, diag := newIsolatedApp(f.env, f.dir, browser, svc)
	if f.Runner == nil {
		f.Runner = app.Runner
	}
	app.Runner, app.hostingTransport = f, f
	app.readiness = f.readiness
	code := ExecuteCommand(NewRootCommand(app), app, args)
	if strings.Contains(out.String()+diag.String(), "host_0000") || len(browser.urls)+len(svc.loginCalls) != 0 {
		f.t.Fatal("credential leak or unexpected login")
	}
	return code, out.String(), diag.String()
}

func (f *hostingFixture) status(args ...string) statusReport {
	f.t.Helper()
	code, out, diag := f.invoke(append([]string{"status", "--json", "--verbose"}, args...)...)
	var got statusReport
	if code != 0 || json.Unmarshal([]byte(out), &got) != nil {
		f.t.Fatalf("unexpected status %d %s %s", code, out, diag)
	}
	return got
}

const externalPath = "/api/v1/sites/site/external/"
const emptyLive = `{"version":1,"site":"site","branch":"main","name":"","url":"https://live.example.org","generation":0,"release_id":null,"upload_id":null,"state":"ready","source":null}`

func TestLegacySiteLabel(t *testing.T) {
	f := newHostingSite(t, "main", "demo-")
	f.serve = func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RequestURI() != "/api/v1/sites/demo-/external/selection?branch=main" {
			t.Fatalf("unexpected request %s", r.URL)
		}
		fmt.Fprint(w, strings.Replace(emptyLive, `"site":"site"`, `"site":"demo-"`, 1))
	}
	f.write("index.html", "unsaved")
	before := f.git("rev-parse", "HEAD")
	for _, cmd := range []string{"share", "status"} {
		if code, out, diag := f.invoke(cmd, "--name", "client", "--json"); code == 0 || !strings.Contains(out, "authorized administrator to rename") {
			t.Fatalf("%s: %s %s", cmd, out, diag)
		}
	}
	if f.tokens != 0 || f.git("rev-parse", "HEAD") != before || runGitOrFail(t, f.env, f.website, "rev-parse", "main") != f.base {
		t.Fatal("attempted deployment")
	}
	if got := f.status(); got.SharedPreview != nil || got.LiveWebsite == nil || got.LiveWebsite.URL != "https://live.example.org" {
		t.Fatalf("lost legacy live site: %+v", got)
	}
}

func TestManagedStatusAndOriginalOutcome(t *testing.T) {
	f := newHostingFixture(t, "main")
	f.serve = func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatal("status must not mutate hosting")
		}
		switch strings.TrimPrefix(r.URL.RequestURI(), externalPath) {
		case "selection?branch=main":
			fmt.Fprint(w, emptyLive)
		case "previews/missing":
			w.WriteHeader(404)
			fmt.Fprint(w, `{"version":1,"error":{"code":"preview_not_found"}}`)
		case "previews/main", "previews/client", "previews/v2", "previews/preview":
			name := strings.TrimPrefix(r.URL.Path, externalPath+"previews/")
			fmt.Fprintf(w, `{"version":1,"site":"site","branch":"p-%s","name":%q,"url":"https://site-%s.example.org:8443/blog/","generation":8,"release_id":71,"upload_id":"b2741131-073e-43d4-8102-cf439b06a040","state":"ready","source":null}`, name, name, name)
		default:
			t.Fatalf("unexpected lookup %s", r.URL)
		}
	}
	for _, name := range []string{"main", "client", "v2", "preview"} {
		var args []string
		if name != "main" {
			args = []string{"--name", name}
		}
		got := f.status(args...)
		if got.Partial || got.LiveWebsite == nil || *got.LiveWebsite.Deployed || got.SharedPreview == nil || got.SharedPreview.Name != name || got.SharedPreview.URL != "https://site-"+name+".example.org:8443/blog/" || *got.SharedPreview.Generation != 8 || *got.SharedPreview.ReleaseID != 71 {
			t.Fatalf("incorrect selection %+v", got)
		}
	}
	f.git("switch", "--detach")
	if got := f.status(); got.SharedPreview != nil || got.LiveWebsite == nil {
		t.Fatalf("guessed preview %+v", got)
	}
	inspections := 0
	f.takeoff = func(s execx.Spec) execx.Result {
		if !slices.Contains(s.Args, "site-status") || !slices.Contains(s.Args, statusUpload) {
			t.Fatalf("unexpected inspection %s", s.Args)
		}
		inspections++
		id := statusUpload
		if inspections > 1 {
			id = statusOperation
		}
		return execx.Result{Stdout: fmt.Sprintf(`{"shared_preview":{"branch":"fallback","deployed":true,"url":"https://wrong.example.org"},"live_website":null,"outcome":{"upload_id":%q,"branch":"client","operation_id":%q,"state":"committed","result":"succeeded"}}`, id, statusOperation)}
	}
	got := f.status("--name", "missing", "--upload", statusUpload)
	if got.Partial || got.SharedPreview != nil || got.LiveWebsite == nil || got.Outcome == nil || got.Outcome.Result != "succeeded" || got.Outcome.UploadID != statusUpload || *got.Outcome.OperationID != statusOperation {
		t.Fatalf("mixed outcome %+v", got)
	}
	got = f.status("--upload", statusUpload)
	if !got.Partial || got.Outcome.Result != "unknown" || got.Outcome.UploadID != statusUpload || inspections != 2 {
		t.Fatalf("unverified outcome %+v", got)
	}
}

func TestStatusUnverifiedAccess(t *testing.T) {
	for _, mode := range []string{"signed out", "wrong site", "ambiguous", "changed push URL", "changed branch", "changed contract"} {
		t.Run(mode, func(t *testing.T) {
			f := newHostingFixture(t, "design")
			switch mode {
			case "signed out":
				f.env = execx.MergeEnv(f.env, "XDG_STATE_HOME="+t.TempDir())
			case "wrong site":
				f.git("remote", "set-url", "origin", "https://example.org/repo.git")
			case "ambiguous":
				f.git("remote", "add", "pfly", f.website)
			case "changed push URL":
				f.helper = func() { f.git("remote", "set-url", "--push", "origin", "https://example.org/repo.git") }
			case "changed branch":
				f.helper = func() { f.git("switch", "-c", "other") }
			case "changed contract":
				f.helper = func() { f.write("mise.toml", managedConfig+"# changed\n") }
			}
			got := f.status("--upload", statusUpload)
			if !got.Partial || got.LocalPreview == nil || got.Git.Revision == "" || got.LiveWebsite != nil || got.SharedPreview != nil || got.Outcome.Result != "unknown" {
				t.Fatalf("invalid partial status %+v", got)
			}
		})
	}
}

func TestManagedDoctorReadsSelection(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	f := newDeployFixture(t, "client")
	f.website = f.addFallback()
	f.write("mise.toml", strings.ReplaceAll(managedConfig, "http://localhost:4000", server.URL))
	f.git("commit", "-am", "Use fixture preview server")
	f.git("push", "pfly", "HEAD:refs/heads/client")
	code, out, diag := f.invoke("doctor", "--json", "--verbose")
	var report doctorJSONOutput
	if code != 0 || json.Unmarshal([]byte(out), &report) != nil || report.LocalPreviewURL != server.URL ||
		!strings.Contains(out, "on pfly") || f.tokens == 0 || len(f.phases) != 0 {
		t.Fatalf("managed doctor: %d %s %s", code, out, diag)
	}
}

func TestStatusInvalidUpload(t *testing.T) {
	f := newHostingFixture(t, "draft")
	for _, id := range []string{"", "invalid", strings.ToUpper(statusUpload), strings.Replace(statusUpload, "-4", "-3", 1), statusUpload + " "} {
		code, out, _ := f.invoke("status", "--json", "--upload="+id)
		if code == 0 || !strings.Contains(out, "invalid_upload_id") || f.tokens != 0 {
			t.Fatalf("accepted invalid selector %s", out)
		}
	}
	repo, env := statusFixture(t)
	if code, out, _ := runStatus(t, repo, env, "--json", "--upload", statusUpload); code == 0 || !strings.Contains(out, "upload_unsupported") {
		t.Fatalf("generic inspection %s", out)
	}
}
