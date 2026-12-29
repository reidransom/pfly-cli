package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/doctor"
	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
	"github.com/reidransom/pfly-cli/internal/output"
)

type spyBrowser struct {
	urls []string
	err  error
}

func (s *spyBrowser) Open(_ context.Context, rawURL string) error {
	s.urls = append(s.urls, rawURL)
	return s.err
}

type spyAuthService struct {
	loginCalls  []auth.LoginOptions
	logoutCalls []string
	loginRes    auth.LoginResult
	loginErr    error
}

func (s *spyAuthService) Login(_ context.Context, opts auth.LoginOptions) (auth.LoginResult, error) {
	s.loginCalls = append(s.loginCalls, opts)
	if s.loginErr != nil {
		return auth.LoginResult{}, s.loginErr
	}
	res := s.loginRes
	if res.Origin == "" {
		res.Origin = opts.Origin
	}
	return res, nil
}

func (s *spyAuthService) Logout(_ context.Context, origin string) (auth.LogoutResult, error) {
	s.logoutCalls = append(s.logoutCalls, origin)
	return auth.LogoutResult{Origin: origin}, nil
}

func isolatedToolEnv(t *testing.T, homeDir string) []string {
	t.Helper()
	return execx.MergeEnv(os.Environ(),
		"HOME="+homeDir,
		"XDG_CONFIG_HOME="+filepath.Join(homeDir, ".config"),
		"XDG_DATA_HOME="+filepath.Join(homeDir, ".local", "share"),
		"XDG_STATE_HOME="+filepath.Join(homeDir, ".local", "state"),
		"XDG_CACHE_HOME="+filepath.Join(homeDir, ".cache"),
		"MISE_DATA_DIR="+filepath.Join(homeDir, ".local", "share", "mise"),
		"MISE_STATE_DIR="+filepath.Join(homeDir, ".local", "state", "mise"),
		"MISE_CACHE_DIR="+filepath.Join(homeDir, ".cache", "mise"),
		"MISE_CONFIG_DIR="+filepath.Join(homeDir, ".config", "mise"),
		"MISE_GLOBAL_CONFIG_FILE="+filepath.Join(homeDir, ".config", "mise", "config.toml"),
		"MISE_TRUSTED_CONFIG_PATHS=",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+filepath.Join(homeDir, ".gitconfig"),
		"GIT_AUTHOR_NAME=Test User",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test User",
		"GIT_COMMITTER_EMAIL=test@example.com",
		"R2WARE_GIT_NO_BROWSER=",
	)
}

func requireRealGitAndMise(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available on PATH")
	}
	if _, err := exec.LookPath("mise"); err != nil {
		t.Skip("mise not available on PATH")
	}
}

func TestLinuxARM64GitMissingGuidance(t *testing.T) {
	const distroHint = "Git is missing or unusable on Linux arm64. Install the git package with your distribution's package manager, then retry the same pFly command."
	for _, tc := range []struct {
		args       []string
		want       string
		bootstraps bool
	}{
		{[]string{"open", "https://example.invalid/fixture.git"}, distroHint, true},
		{[]string{"preview"}, distroHint, true},
		{[]string{"doctor"}, distroHint, true},
		{[]string{"login", "--headless", "--origin", "https://example.invalid"}, distroHint, true},
		{[]string{"status"}, "The tool needed to inspect saved revisions is missing. Run pfly open to prepare the workspace.", false},
		{[]string{"sync"}, "Run pfly open to prepare the workspace before continuing.", false},
	} {
		t.Run(tc.args[0], func(t *testing.T) {
			for _, jsonMode := range []bool{false, true} {
				var stdout, stderr bytes.Buffer
				var checkedMise bool
				app := &App{
					GOOS:   "linux",
					GOARCH: "arm64",
					Stdout: &stdout,
					Stderr: &stderr,
					Runner: &cliFakeRunner{
						paths: map[string]string{"mise": "/tool/bin/mise"},
						handler: func(spec execx.Spec) (execx.Result, error) {
							if spec.Name != "/tool/bin/mise" || strings.Join(spec.Args, " ") != "--version" {
								t.Fatalf("unexpected subprocess: %s %v", spec.Name, spec.Args)
							}
							checkedMise = true
							return execx.Result{}, nil
						},
					},
					Environ: func() []string { return []string{"HOME=" + t.TempDir()} },
				}
				args := tc.args
				if jsonMode {
					args = append(append([]string{}, args...), "--json")
				}
				if exit := ExecuteCommand(NewRootCommand(app), app, args); exit != 1 || checkedMise != tc.bootstraps {
					t.Fatalf("exit = %d, checked mise = %t; stdout = %q, stderr = %q", exit, checkedMise, &stdout, &stderr)
				}
				if jsonMode {
					if stderr.Len() != 0 {
						t.Fatalf("unexpected stderr: %q", &stderr)
					}
					assertJSONError(t, stdout.String(), tc.args[0], "git_missing", tc.want, "")
				} else if stdout.Len() != 0 || stderr.String() != "Error: "+tc.want+"\n" {
					t.Fatalf("unexpected output: stdout = %q, stderr = %q", &stdout, &stderr)
				}
			}
		})
	}
}

func runGitOrFail(t *testing.T, env []string, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func createBareFixtureRepo(t *testing.T, env []string, slug, miseTOML string) (barePath string) {
	t.Helper()
	root := t.TempDir()
	barePath = filepath.Join(root, slug+".git")
	seedDir := filepath.Join(root, "seed")

	if err := os.MkdirAll(seedDir, 0o755); err != nil {
		t.Fatalf("mkdir seed: %v", err)
	}
	runGitOrFail(t, env, root, "init", "--bare", "--initial-branch=main", barePath)
	runGitOrFail(t, env, seedDir, "init", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(seedDir, "index.html"), []byte("<h1>Hello Website</h1>\n"), 0o644); err != nil {
		t.Fatalf("write index.html: %v", err)
	}
	if miseTOML != "" {
		if err := os.WriteFile(filepath.Join(seedDir, "mise.toml"), []byte(miseTOML), 0o644); err != nil {
			t.Fatalf("write mise.toml: %v", err)
		}
	}
	runGitOrFail(t, env, seedDir, "add", ".")
	runGitOrFail(t, env, seedDir, "commit", "-m", "initial site")
	runGitOrFail(t, env, seedDir, "remote", "add", "origin", barePath)
	runGitOrFail(t, env, seedDir, "push", "-u", "origin", "main")
	return barePath
}

func createLocalFixtureRepo(t *testing.T, env []string, miseTOML string) string {
	t.Helper()
	repoDir := filepath.Join(t.TempDir(), "site")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir site: %v", err)
	}
	runGitOrFail(t, env, repoDir, "init", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(repoDir, "index.html"), []byte("<h1>Local Site</h1>\n"), 0o644); err != nil {
		t.Fatalf("write index.html: %v", err)
	}
	if miseTOML != "" {
		if err := os.WriteFile(filepath.Join(repoDir, "mise.toml"), []byte(miseTOML), 0o644); err != nil {
			t.Fatalf("write mise.toml: %v", err)
		}
	}
	runGitOrFail(t, env, repoDir, "add", ".")
	runGitOrFail(t, env, repoDir, "commit", "-m", "initial commit")
	return repoDir
}

func compliantMiseTOML(previewURL, deployMarker string) string {
	return fmt.Sprintf(`[tasks.preview]
description = "Start Local Preview"
run = '''
echo "starting preview server on stderr" >&2
printf '{"url":%q}\n'
'''

[tasks.local-status]
description = "Inspect Local Preview status"
run = '''
echo "checking local status on stderr" >&2
printf '{"running":true,"url":%q}\n'
'''

[tasks.remote-status]
description = "Inspect remote website status"
run = '''
echo "checking remote status on stderr" >&2
printf '{"shared_preview":null,"live_website":null}\n'
'''

[tasks.deploy]
description = "Deploy website"
run = '''
touch %q
printf '{"url":"https://example.com","branch":"preview","environment":"preview"}\n'
'''
`, previewURL, previewURL, deployMarker)
}

func newIsolatedApp(env []string, cwd string, opener *spyBrowser, authSvc AuthService) (*App, *bytes.Buffer, *bytes.Buffer) {
	var stdout, stderr bytes.Buffer
	app := &App{
		Runner:      execx.NewOSRunner(env),
		AuthService: authSvc,
		Browser:     opener,
		Stdout:      &stdout,
		Stderr:      &stderr,
		Getenv:      func(k string) string { v, _ := execx.EnvValue(env, k); return v },
		Environ:     func() []string { return env },
		Getwd:       func() (string, error) { return cwd, nil },
	}
	return app, &stdout, &stderr
}

func assertNoGitOrMiseJargon(t *testing.T, text string) {
	t.Helper()
	lower := strings.ToLower(text)
	for _, forbidden := range []string{"git", "mise", "clone", "branch", "checkout", "commit", "push"} {
		if strings.Contains(lower, forbidden) {
			t.Errorf("human output contains technical jargon %q:\n%s", forbidden, text)
		}
	}
}

func TestEndToEnd_OpenAndPreviewWithBareRepoAndRealMise(t *testing.T) {
	requireRealGitAndMise(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	homeDir := t.TempDir()
	env := isolatedToolEnv(t, homeDir)
	deployMarker := filepath.Join(t.TempDir(), "deploy-was-called")
	bareRepo := createBareFixtureRepo(t, env, "my-site", compliantMiseTOML(srv.URL, deployMarker))
	workParent := t.TempDir()

	// 1. pfly open <bare-repo> --no-browser clones into ./my-site, keeps the default checkout,
	// trusts root mise.toml, runs mise install + preview, and prints PRD §9 human output.
	browserSpy := &spyBrowser{}
	authSpy := &spyAuthService{}
	app, stdout, stderr := newIsolatedApp(env, workParent, browserSpy, authSpy)
	code := ExecuteCommand(NewRootCommand(app), app, []string{"open", bareRepo, "--no-browser"})
	if code != 0 {
		t.Fatalf("pfly open failed (code %d): stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("expected empty stderr in default mode, got %q", stderr.String())
	}
	if len(authSpy.loginCalls) != 0 {
		t.Errorf("local bare repo should not trigger r2ware login, got calls: %+v", authSpy.loginCalls)
	}
	if len(browserSpy.urls) != 0 {
		t.Errorf("--no-browser should suppress browser launch, got %v", browserSpy.urls)
	}

	out := stdout.String()
	for _, want := range []string{
		"✓ Preparing your website workspace",
		"✓ Installing required tools",
		"✓ Downloading your website",
		"✓ Starting Local Preview",
		"Your website is ready to edit.",
		"Local Preview: " + srv.URL,
		"Your Live Website has not changed.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout missing %q:\n%s", want, out)
		}
	}
	assertNoGitOrMiseJargon(t, out)

	clonedDir := filepath.Join(workParent, "my-site")
	branch := runGitOrFail(t, env, clonedDir, "symbolic-ref", "--short", "HEAD")
	if branch != "main" {
		t.Fatalf("cloned repo branch = %q, want main", branch)
	}

	// 2. Edit a file inside ./my-site, then re-run pfly open <bare-repo> --no-browser
	// to verify workspace reuse without overwriting edits.
	indexPath := filepath.Join(clonedDir, "index.html")
	editedContent := "<h1>Edited By Owner</h1>\n"
	if err := os.WriteFile(indexPath, []byte(editedContent), 0o644); err != nil {
		t.Fatalf("write local edit: %v", err)
	}

	app2, stdout2, stderr2 := newIsolatedApp(env, workParent, &spyBrowser{}, authSpy)
	code = ExecuteCommand(NewRootCommand(app2), app2, []string{"open", bareRepo, "--no-browser"})
	if code != 0 {
		t.Fatalf("re-run pfly open failed (code %d): stdout=%q stderr=%q", code, stdout2.String(), stderr2.String())
	}
	if !strings.Contains(stdout2.String(), "Reopening your website") || strings.Contains(stdout2.String(), "Downloading") {
		t.Fatalf("incorrect progress for an existing website: %s", stdout2)
	}
	gotContent, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	if string(gotContent) != editedContent {
		t.Fatalf("local edit was overwritten: got %q, want %q", string(gotContent), editedContent)
	}

	// 3. pfly open <bare-repo> --json emits structured envelope and never opens browser.
	browserSpyJSON := &spyBrowser{}
	app3, stdout3, stderr3 := newIsolatedApp(env, workParent, browserSpyJSON, authSpy)
	code = ExecuteCommand(NewRootCommand(app3), app3, []string{"open", bareRepo, "--json"})
	if code != 0 {
		t.Fatalf("pfly open --json failed (code %d): stdout=%q stderr=%q", code, stdout3.String(), stderr3.String())
	}
	if stderr3.Len() != 0 {
		t.Errorf("stderr should be empty in --json mode, got %q", stderr3.String())
	}
	if len(browserSpyJSON.urls) != 0 {
		t.Errorf("--json mode should not open browser, got %v", browserSpyJSON.urls)
	}
	var openPayload map[string]any
	if err := json.Unmarshal(stdout3.Bytes(), &openPayload); err != nil {
		t.Fatalf("open --json invalid JSON: %v\nraw: %q", err, stdout3.String())
	}
	if openPayload["ok"] != true ||
		openPayload["command"] != "open" ||
		openPayload["workspace"] != clonedDir ||
		openPayload["branch"] != "main" ||
		openPayload["local_preview_url"] != srv.URL ||
		openPayload["live_website_changed"] != false {
		t.Errorf("unexpected open --json payload: %+v", openPayload)
	}

	// 4. pfly open without --no-browser launches browser with preview URL.
	browserSpyOpen := &spyBrowser{}
	app4, _, stderr4 := newIsolatedApp(env, workParent, browserSpyOpen, authSpy)
	code = ExecuteCommand(NewRootCommand(app4), app4, []string{"open", bareRepo})
	if code != 0 {
		t.Fatalf("pfly open (with browser) failed (code %d): stderr=%q", code, stderr4.String())
	}
	if len(browserSpyOpen.urls) != 1 || browserSpyOpen.urls[0] != srv.URL {
		t.Errorf("expected browser opened once with %q, got %v", srv.URL, browserSpyOpen.urls)
	}

	// 5. pfly preview --no-browser (human mode) from inside cloned workspace.
	browserSpyPreview := &spyBrowser{}
	app5, stdout5, stderr5 := newIsolatedApp(env, clonedDir, browserSpyPreview, authSpy)
	code = ExecuteCommand(NewRootCommand(app5), app5, []string{"preview", "--no-browser"})
	if code != 0 {
		t.Fatalf("pfly preview failed (code %d): stdout=%q stderr=%q", code, stdout5.String(), stderr5.String())
	}
	if stderr5.Len() != 0 {
		t.Errorf("expected empty stderr for preview, got %q", stderr5.String())
	}
	if len(browserSpyPreview.urls) != 0 {
		t.Errorf("--no-browser should suppress browser launch, got %v", browserSpyPreview.urls)
	}
	previewOut := stdout5.String()
	for _, want := range []string{
		"✓ Starting Local Preview",
		"Local Preview: " + srv.URL,
		"Your Live Website has not changed.",
	} {
		if !strings.Contains(previewOut, want) {
			t.Errorf("preview stdout missing %q:\n%s", want, previewOut)
		}
	}
	assertNoGitOrMiseJargon(t, previewOut)

	// 6. pfly preview --no-browser --json returns Local Preview URL and live_website_changed: false.
	app6, stdout6, stderr6 := newIsolatedApp(env, clonedDir, &spyBrowser{}, authSpy)
	code = ExecuteCommand(NewRootCommand(app6), app6, []string{"preview", "--no-browser", "--json"})
	if code != 0 {
		t.Fatalf("pfly preview --json failed (code %d): stdout=%q stderr=%q", code, stdout6.String(), stderr6.String())
	}
	if stderr6.Len() != 0 {
		t.Errorf("stderr should be empty in preview --json mode, got %q", stderr6.String())
	}
	var previewPayload map[string]any
	if err := json.Unmarshal(stdout6.Bytes(), &previewPayload); err != nil {
		t.Fatalf("preview --json invalid JSON: %v\nraw: %q", err, stdout6.String())
	}
	if previewPayload["ok"] != true ||
		previewPayload["command"] != "preview" ||
		previewPayload["workspace"] != clonedDir ||
		previewPayload["branch"] != "main" ||
		previewPayload["local_preview_url"] != srv.URL ||
		previewPayload["live_website_changed"] != false {
		t.Errorf("unexpected preview --json payload: %+v", previewPayload)
	}

	// Confirm deploy was never invoked during open or preview.
	if _, err := os.Stat(deployMarker); !os.IsNotExist(err) {
		t.Fatalf("deploy task should never be invoked by open or preview")
	}
}

func TestPreviewFollowsGitCheckoutSignedOut(t *testing.T) {
	requireRealGitAndMise(t)
	env := isolatedToolEnv(t, t.TempDir())
	marker := filepath.Join(t.TempDir(), "preview.html")
	srv := httptest.NewServer(http.FileServer(http.Dir(filepath.Dir(marker))))
	defer srv.Close()
	contract := strings.Replace(compliantMiseTOML(srv.URL+"/preview.html", ""), "echo \"starting preview server on stderr\" >&2",
		fmt.Sprintf("cp index.html %q", marker), 1)
	dir := createLocalFixtureRepo(t, env, contract)
	authSpy := &spyAuthService{}
	for _, branch := range []string{"main", "placeholder", "feature/new-header", ""} {
		if branch == "" {
			runGitOrFail(t, env, dir, "switch", "--detach", "main")
		} else if branch != "main" {
			runGitOrFail(t, env, dir, "switch", "-c", branch)
		}
		text := "unsaved:" + branch
		if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
		refs := runGitOrFail(t, env, dir, "show-ref", "--head")
		app, stdout, stderr := newIsolatedApp(env, t.TempDir(), &spyBrowser{}, authSpy)
		code := ExecuteCommand(NewRootCommand(app), app, []string{"preview", "--dir", dir, "--json"})
		var result previewJSONOutput
		if code != 0 || json.Unmarshal(stdout.Bytes(), &result) != nil || result.Branch != branch ||
			len(authSpy.loginCalls) != 0 || runGitOrFail(t, env, dir, "show-ref", "--head") != refs {
			t.Fatalf("preview %q exit=%d stdout=%s stderr=%s", branch, code, stdout, stderr)
		}
		if data, err := os.ReadFile(marker); err != nil || string(data) != text {
			t.Fatalf("preview page %q: %s %v", branch, data, err)
		}
		if branch != "" {
			runGitOrFail(t, env, dir, "commit", "-am", text)
		}
	}

	// Non-git directory returns not_git_repo.
	notRepo := t.TempDir()
	app3, stdout3, _ := newIsolatedApp(env, notRepo, &spyBrowser{}, nil)
	code := ExecuteCommand(NewRootCommand(app3), app3, []string{"preview", "--no-browser", "--json"})
	if code == 0 {
		t.Fatalf("expected failure outside git repo")
	}
	var envErr output.ErrorEnvelope
	if err := json.Unmarshal(stdout3.Bytes(), &envErr); err != nil {
		t.Fatalf("invalid error JSON: %v\nraw: %q", err, stdout3.String())
	}
	if envErr.Error.Code != gitx.CodeNotGitRepo {
		t.Errorf("error code = %q, want %q", envErr.Error.Code, gitx.CodeNotGitRepo)
	}
}

func TestEarlyDirectoryFailureDetails(t *testing.T) {
	for _, tc := range []struct{ command, stderr string }{
		{"doctor", "Error: Could not determine the repository folder.\ngetwd: password=[REDACTED]\n"},
		{"preview", "Error: Could not determine the website folder. Open your website folder and try again.\n"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			app, stdout, stderr := newIsolatedApp(isolatedToolEnv(t, t.TempDir()), "", nil, nil)
			app.Runner = &cliFakeRunner{
				paths: map[string]string{"mise": "/bin/mise", "git": "/bin/git"},
				handler: func(spec execx.Spec) (execx.Result, error) {
					if len(spec.Args) != 1 || spec.Args[0] != "--version" {
						t.Fatalf("unexpected command: %s %v", spec.Name, spec.Args)
					}
					return execx.Result{Stdout: "1.0.0\n"}, nil
				},
			}
			app.Getwd = func() (string, error) { return "", errors.New("getwd: password=verysecret") }
			code := ExecuteCommand(NewRootCommand(app), app, []string{tc.command})
			if code != 1 || stdout.Len() != 0 || stderr.String() != tc.stderr {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
			}
		})
	}
}

func TestEndToEnd_DoctorCompliantAndFailureModes(t *testing.T) {
	requireRealGitAndMise(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Allocate a guaranteed-closed loopback TCP port for unreachable URL testing.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	closedURL := "http://" + ln.Addr().String()
	_ = ln.Close()

	t.Run("compliant repo passes all checks without modifying branch or calling deploy", func(t *testing.T) {
		homeDir := t.TempDir()
		env := isolatedToolEnv(t, homeDir)
		deployMarker := filepath.Join(t.TempDir(), "deploy-invoked")
		repoDir := createLocalFixtureRepo(t, env, compliantMiseTOML(srv.URL, deployMarker))

		origin := t.TempDir()
		runGitOrFail(t, env, origin, "init", "--bare", "--initial-branch=main")
		runGitOrFail(t, env, repoDir, "remote", "add", "origin", origin)
		runGitOrFail(t, env, repoDir, "push", "-u", "origin", "main")

		// Human mode.
		app, stdout, stderr := newIsolatedApp(env, repoDir, nil, nil)
		code := ExecuteCommand(NewRootCommand(app), app, []string{"doctor"})
		if code != 0 {
			t.Fatalf("pfly doctor failed (code %d): stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		if stderr.Len() != 0 {
			t.Errorf("expected empty stderr, got %q", stderr.String())
		}
		for _, checkName := range []string{
			doctor.CheckGitRepo,
			doctor.CheckRemoteMain,
			doctor.CheckMiseTOML,
			doctor.CheckMiseInstall,
			doctor.CheckRequiredTasks,
			doctor.CheckTaskPreview,
			doctor.CheckTaskLocalStatus,
			doctor.CheckTaskRemoteStatus,
		} {
			if !strings.Contains(stdout.String(), "✓ "+checkName+":") {
				t.Errorf("human doctor output missing passing check %q:\n%s", checkName, stdout.String())
			}
		}
		if !strings.Contains(stdout.String(), "All repository checks passed.") {
			t.Errorf("human doctor output missing pass summary:\n%s", stdout.String())
		}

		// JSON mode.
		appJSON, stdoutJSON, stderrJSON := newIsolatedApp(env, repoDir, nil, nil)
		code = ExecuteCommand(NewRootCommand(appJSON), appJSON, []string{"doctor", "--json"})
		if code != 0 {
			t.Fatalf("pfly doctor --json failed (code %d): stdout=%q stderr=%q", code, stdoutJSON.String(), stderrJSON.String())
		}
		if stderrJSON.Len() != 0 {
			t.Errorf("expected empty stderr in --json mode, got %q", stderrJSON.String())
		}
		var docResp struct {
			OK              bool           `json:"ok"`
			Command         string         `json:"command"`
			RepoRoot        string         `json:"repo_root"`
			LocalPreviewURL string         `json:"local_preview_url"`
			Checks          []doctor.Check `json:"checks"`
		}
		if err := json.Unmarshal(stdoutJSON.Bytes(), &docResp); err != nil {
			t.Fatalf("doctor --json invalid JSON: %v\nraw: %q", err, stdoutJSON.String())
		}
		if !docResp.OK || docResp.Command != "doctor" || docResp.LocalPreviewURL != srv.URL || len(docResp.Checks) != 8 {
			t.Fatalf("unexpected doctor --json response: %+v", docResp)
		}
		for _, c := range docResp.Checks {
			if !c.Passed {
				t.Errorf("check %q failed unexpectedly: %+v", c.Name, c)
			}
		}

		// Verify deploy was NEVER invoked and Git branch was NOT mutated.
		if _, err := os.Stat(deployMarker); !os.IsNotExist(err) {
			t.Fatalf("pfly doctor MUST NEVER invoke mise run deploy")
		}
		if branch := runGitOrFail(t, env, repoDir, "symbolic-ref", "--short", "HEAD"); branch != "main" {
			t.Fatalf("pfly doctor mutated git branch to %q, want main", branch)
		}
	})

	failureCases := []struct {
		name           string
		miseTOML       string
		wantFailedName string
		wantHintSubstr string
	}{
		{
			name: "missing remote-status task",
			miseTOML: fmt.Sprintf(`[tasks.preview]
run = '''printf '{"url":%q}\n''''

[tasks.local-status]
run = '''printf '{"running":true,"url":%q}\n''''

[tasks.deploy]
run = "echo deploy"
`, srv.URL, srv.URL),
			wantFailedName: doctor.CheckRequiredTasks,
			wantHintSubstr: "[tasks.remote-status]",
		},
		{
			name: "missing deploy task",
			miseTOML: fmt.Sprintf(`[tasks.preview]
run = '''printf '{"url":%q}\n''''

[tasks.local-status]
run = '''printf '{"running":true,"url":%q}\n''''

[tasks.remote-status]
run = '''printf '{"shared_preview":null,"live_website":null}\n''''
`, srv.URL, srv.URL),
			wantFailedName: doctor.CheckRequiredTasks,
			wantHintSubstr: "[tasks.deploy]",
		},
		{
			name: "preview writes non-JSON noise to stdout",
			miseTOML: fmt.Sprintf(`[tasks.preview]
run = '''
echo "Building website..."
printf '{"url":%q}\n'
'''

[tasks.local-status]
run = '''printf '{"running":true,"url":%q}\n''''

[tasks.remote-status]
run = '''printf '{"shared_preview":null,"live_website":null}\n''''

[tasks.deploy]
run = "echo deploy"
`, srv.URL, srv.URL),
			wantFailedName: doctor.CheckTaskPreview,
			wantHintSubstr: "stdout",
		},
		{
			name: "preview returns unreachable URL",
			miseTOML: fmt.Sprintf(`[tasks.preview]
run = '''printf '{"url":%q}\n''''

[tasks.local-status]
run = '''printf '{"running":true,"url":%q}\n''''

[tasks.remote-status]
run = '''printf '{"shared_preview":null,"live_website":null}\n''''

[tasks.deploy]
run = "echo deploy"
`, closedURL, closedURL),
			wantFailedName: doctor.CheckTaskPreview,
			wantHintSubstr: "listening",
		},
		{
			name: "local-status returns invalid JSON",
			miseTOML: fmt.Sprintf(`[tasks.preview]
run = '''printf '{"url":%q}\n''''

[tasks.local-status]
run = "echo not-json"

[tasks.remote-status]
run = '''printf '{"shared_preview":null,"live_website":null}\n''''

[tasks.deploy]
run = "echo deploy"
`, srv.URL),
			wantFailedName: doctor.CheckTaskLocalStatus,
			wantHintSubstr: "[tasks.local-status]",
		},
		{
			name: "local-status reports running == false",
			miseTOML: fmt.Sprintf(`[tasks.preview]
run = '''printf '{"url":%q}\n''''

[tasks.local-status]
run = '''printf '{"running":false}\n''''

[tasks.remote-status]
run = '''printf '{"shared_preview":null,"live_website":null}\n''''

[tasks.deploy]
run = "echo deploy"
`, srv.URL),
			wantFailedName: doctor.CheckTaskLocalStatus,
			wantHintSubstr: "running = true",
		},
		{
			name: "remote-status returns invalid JSON",
			miseTOML: fmt.Sprintf(`[tasks.preview]
run = '''printf '{"url":%q}\n''''

[tasks.local-status]
run = '''printf '{"running":true,"url":%q}\n''''

[tasks.remote-status]
run = "echo not-json"

[tasks.deploy]
run = "echo deploy"
`, srv.URL, srv.URL),
			wantFailedName: doctor.CheckTaskRemoteStatus,
			wantHintSubstr: "[tasks.remote-status]",
		},
	}

	for _, tc := range failureCases {
		t.Run(tc.name, func(t *testing.T) {
			homeDir := t.TempDir()
			env := isolatedToolEnv(t, homeDir)
			repoDir := createLocalFixtureRepo(t, env, tc.miseTOML)

			// Human mode exits non-zero and prints failing check + hint.
			app, stdout, stderr := newIsolatedApp(env, repoDir, nil, nil)
			code := ExecuteCommand(NewRootCommand(app), app, []string{"doctor", "--timeout", "10s"})
			if code == 0 {
				t.Fatalf("expected non-zero exit code, got 0; stdout=%q", stdout.String())
			}
			if stderr.Len() != 0 {
				t.Errorf("expected no duplicate stderr after rendered checklist, got %q", stderr.String())
			}
			if !strings.Contains(stdout.String(), "✗ "+tc.wantFailedName+":") {
				t.Errorf("human output missing failing check %q:\n%s", tc.wantFailedName, stdout.String())
			}
			if !strings.Contains(stdout.String(), "Hint:") || !strings.Contains(stdout.String(), tc.wantHintSubstr) {
				t.Errorf("human output missing hint %q:\n%s", tc.wantHintSubstr, stdout.String())
			}

			// JSON mode exits non-zero and emits ONE valid JSON object with ok=false and checks[].
			appJSON, stdoutJSON, stderrJSON := newIsolatedApp(env, repoDir, nil, nil)
			code = ExecuteCommand(NewRootCommand(appJSON), appJSON, []string{"doctor", "--json", "--timeout", "10s"})
			if code == 0 {
				t.Fatalf("expected non-zero exit code in --json mode, got 0")
			}
			if stderrJSON.Len() != 0 {
				t.Errorf("expected empty stderr in --json mode, got %q", stderrJSON.String())
			}

			var docResp struct {
				OK      bool                `json:"ok"`
				Command string              `json:"command"`
				Checks  []doctor.Check      `json:"checks"`
				Error   *output.ErrorDetail `json:"error"`
			}
			if err := json.Unmarshal(stdoutJSON.Bytes(), &docResp); err != nil {
				t.Fatalf("doctor --json emitted invalid or multi-object JSON: %v\nraw: %q", err, stdoutJSON.String())
			}
			if docResp.OK {
				t.Fatalf("expected ok=false, got true")
			}
			if docResp.Command != "doctor" || docResp.Error == nil || docResp.Error.Code != "doctor_failed" {
				t.Fatalf("unexpected error envelope fields: %+v", docResp)
			}

			var foundFailed bool
			for _, c := range docResp.Checks {
				if c.Name == tc.wantFailedName && !c.Passed {
					foundFailed = true
					if !strings.Contains(c.Hint, tc.wantHintSubstr) {
						t.Errorf("check %q hint = %q, want substring %q", c.Name, c.Hint, tc.wantHintSubstr)
					}
				}
			}
			if !foundFailed {
				t.Errorf("expected check %q to fail in checks: %+v", tc.wantFailedName, docResp.Checks)
			}
		})
	}
}

func TestNeedsR2wareAuth(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"expfly", true},
		{"https://r2ware.dev/git/expfly.git", true},
		{"https://src.r2ware.dev/org/expfly.git", true},
		{"https://github.com/org/repo.git", false},
		{"git@r2ware.dev:org/expfly.git", false},
		{"file:///tmp/expfly.git", false},
		{"/tmp/expfly.git", false},
	}

	for _, tc := range cases {
		target, err := gitx.ParseRepoTarget(tc.raw, gitx.DefaultOrigin)
		if err != nil {
			t.Fatalf("ParseRepoTarget(%q): %v", tc.raw, err)
		}
		if got := needsR2wareAuth(target); got != tc.want {
			t.Errorf("needsR2wareAuth(%q) = %v, want %v (target=%+v)", tc.raw, got, tc.want, target)
		}
	}
}

func TestOpenCommand_TriggersAuthForR2wareSlug(t *testing.T) {
	authSpy := &spyAuthService{
		loginErr: errors.New("cancelled by user"),
	}

	tmp := t.TempDir()
	runner := &cliFakeRunner{
		paths: map[string]string{
			"mise": "/usr/local/bin/mise",
			"git":  "/usr/bin/git",
		},
		handler: func(spec execx.Spec) (execx.Result, error) {
			if len(spec.Args) == 1 && spec.Args[0] == "--version" {
				return execx.Result{Stdout: "1.0.0\n"}, nil
			}
			return execx.Result{ExitCode: 1}, fmt.Errorf("unexpected command: %s %v", spec.Name, spec.Args)
		},
	}

	var stdout, stderr bytes.Buffer
	env := []string{"HOME=" + tmp, "PATH=/usr/local/bin:/usr/bin"}
	app := &App{
		Runner:      runner,
		AuthService: authSpy,
		Stdout:      &stdout,
		Stderr:      &stderr,
		GOOS:        "linux",
		Getenv:      func(k string) string { v, _ := execx.EnvValue(env, k); return v },
		Environ:     func() []string { return env },
		Getwd:       func() (string, error) { return tmp, nil },
	}

	code := ExecuteCommand(NewRootCommand(app), app, []string{"open", "expfly", "--no-browser", "--json"})
	if code == 0 {
		t.Fatalf("expected failure when auth fails")
	}
	if len(authSpy.loginCalls) != 1 || authSpy.loginCalls[0].Origin != auth.DefaultOrigin || !authSpy.loginCalls[0].NoBrowser {
		t.Fatalf("unexpected auth login calls: %+v", authSpy.loginCalls)
	}

	var envErr output.ErrorEnvelope
	if err := json.Unmarshal(stdout.Bytes(), &envErr); err != nil {
		t.Fatalf("invalid JSON error: %v\nraw: %q", err, stdout.String())
	}
	if envErr.Error.Code != "login_failed" {
		t.Errorf("error code = %q, want login_failed", envErr.Error.Code)
	}
}

func TestTranslateErrorMappings(t *testing.T) {
	gitCases := []struct {
		code string
		want string
	}{
		{gitx.CodeInvalidRepoTarget, "Invalid website repository."},
		{gitx.CodeInvalidBranchName, "Invalid working version name."},
		{gitx.CodeNotGitRepo, "This folder is not a website workspace."},
		{gitx.CodeNoOrigin, "This workspace is not connected to an online website repository."},
		{gitx.CodeRepoMismatch, "Target folder already contains a different website."},
		{gitx.CodeTargetNotEmpty, "Target folder already exists and is not empty."},
		{gitx.CodeDetachedHead, "Workspace is not on a working version."},
		{gitx.CodeDirtyWorktree, "Your website has unsaved local changes."},
	}
	for _, tc := range gitCases {
		got := translateError(&gitx.Error{Code: tc.code, Message: "raw git msg", Details: "raw detail"}, "fallback", "fallback msg")
		if got.Code != tc.code || got.Message != tc.want || got.Details != "raw detail" {
			t.Errorf("gitx %s => (%q, %q, %q), want (%q, %q, raw detail)", tc.code, got.Code, got.Message, got.Details, tc.code, tc.want)
		}
	}

	miseCases := []struct {
		code string
		want string
	}{
		{misex.CodeMissingMiseTOML, "Website workspace is missing its project configuration."},
		{misex.CodeMiseTrustFailed, "Could not prepare your website workspace."},
		{misex.CodeMiseInstall, "Could not install required tools."},
		{misex.CodeMiseTasksFailed, "Could not inspect website tasks."},
		{misex.CodePreviewFailed, "Could not start Local Preview."},
		{misex.CodeStatusFailed, "Could not inspect website status."},
	}
	for _, tc := range miseCases {
		got := translateError(&misex.Error{Code: tc.code, Message: "raw mise msg", Details: "stderr output"}, "fallback", "fallback msg")
		if got.Code != tc.code || got.Message != tc.want || got.Details != "stderr output" {
			t.Errorf("misex %s => (%q, %q, %q), want (%q, %q, stderr output)", tc.code, got.Code, got.Message, got.Details, tc.code, tc.want)
		}
	}
}

func TestWorkspaceGuidance(t *testing.T) {
	const detail = "MERGE_HEAD mise.toml JSON object uncommitted changes detached HEAD"
	git := func(code string) error {
		return fmt.Errorf("wrapped: %w", &gitx.Error{Code: code, Details: detail})
	}
	mise := func(code string) error {
		return fmt.Errorf("wrapped: %w", &misex.Error{Code: code, Details: detail})
	}
	for _, tc := range []struct {
		command string
		err     error
		want    string
	}{
		{"open", git(gitx.CodeDirtyWorktree), "Save or set aside your edits"},
		{"preview", git(gitx.CodeInvalidBranchName), "Invalid working version name. Choose a non-live name"},
		{"sync", git(gitx.CodeInvalidBranchName), "Open a non-live working version"},
		{"share", git(gitx.CodeDetachedHead), "Open a non-live working version"},
		{"sync", git(gitx.CodeWorkspaceBusy), "Try again when it finishes"},
		{"share", git(gitx.CodeOperationInProgress), "Ask the developer to inspect the workspace"},
		{"publish", git(gitx.CodeWorkspaceChanged), "Check pfly status"},
		{"sync", git(gitx.CodeDefaultBranchMismatch), "misconfigured. Ask the developer to finish"},
		{"share", git(gitx.CodeRemoteMainMissing), "missing online. Ask the developer to finish"},
		{"publish", git(gitx.CodePushDestination), "misconfigured. Ask the developer to check"},
		{"share", git(gitx.CodeNoOrigin), "missing. Ask the developer to check"},
		{"publish", git(gitx.CodeIdentityMissing), "name and email to save changes. Run pfly login"},
		{"open", mise(misex.CodeMissingMiseTOML), "Ask the developer to restore"},
		{"share", mise(misex.CodeMiseTasksFailed), "Could not check the website setup. Ask the developer"},
		{"preview", mise(misex.CodePreviewFailed), "Could not start Local Preview. Ask the developer"},
		{"open", git(gitx.CodeGitCommand), "Command failed. Try again with --verbose"},
		{"sync", mise(misex.CodeMiseCommand), "Command failed. Try again with --verbose"},
		{"login", NewError("login_failed", "Could not connect to your account.").WithDetails(detail), "your account. Check your connection"},
		{"logout", NewError("logout_failed", "Could not sign out of your account.").WithDetails(detail), "your account. Check your connection"},
		{"open", git("other"), "Command failed."},
	} {
		failure := translateError(tc.err, "fallback", "Command failed.")
		got := presentError(tc.command, tc.err, failure, "", false)
		verbose := presentError(tc.command, tc.err, failure, "", true)
		if !strings.Contains(got.message, tc.want) || got.details != "" || strings.Contains(got.message, detail) ||
			verbose.message != got.message || verbose.details != detail || failure.Details != detail {
			t.Errorf("%s %s: got %+v, verbose %+v; want %q", tc.command, failure.Code, got, verbose, tc.want)
		}
	}
}

func TestWorkspaceRefusals(t *testing.T) {
	const dirty = "Your website has unsaved local changes."
	const save = "Save the changes in your workspace before continuing."
	const switchDetails = "save, commit, or discard your local changes before switching branches"
	const missing = "Ask the developer to add a deployment task to the website configuration."
	for _, tc := range []struct {
		args, code, message, details, action string
	}{
		{"preview --branch preview", gitx.CodeDirtyWorktree, dirty, switchDetails, "Save or set aside your edits before switching working versions"},
		{"sync", gitx.CodeDirtyWorktree, dirty, save, "Save your edits before syncing"},
		{"publish --confirm", gitx.CodeDirtyWorktree, dirty, save, "Run pfly publish to review a new publication plan"},
		{"share", misex.CodeMiseTasksFailed, "Could not inspect website tasks.", missing, "Ask the developer to update the website configuration"},
		{"share", gitx.CodeAccessDenied, "You do not have permission to save changes online.", "", "Run pfly login or ask the website owner"},
		{"share", gitx.CodePushUnknown, "Could not verify whether your changes were saved online.", "", "Check the online version"},
		{"share", gitx.CodeGitCommand, "Could not share your website.", "blocked by hook", "try again with --verbose"},
	} {
		t.Run(tc.args+"/"+tc.code, func(t *testing.T) {
			t.Parallel()
			f := publishFixture(t)
			before := f.git("rev-parse", "HEAD")
			args := strings.Fields(tc.args)
			diagnostic := tc.details
			switch tc.code {
			case misex.CodeMiseTasksFailed:
				f.write("mise.toml", "[tools]\n")
			case gitx.CodeAccessDenied:
				f.write(filepath.Join(f.bare, "hooks/pre-receive"), "#!/bin/sh\necho 'permission denied password=secret-example' >&2\nexit 1\n")
				diagnostic = "permission to push this branch"
			case gitx.CodePushUnknown:
				diagnostic = "Could not verify the push"
			case gitx.CodeGitCommand:
				f.write("edit", "unsaved")
				f.git("add", "edit")
				f.write(".git/hooks/pre-commit", "#!/bin/sh\necho 'blocked by hook' >&2\nexit 1\n")
			}
			var machine string
			for _, flags := range [][]string{nil, {"--verbose"}, {"--json"}, {"--json", "--verbose"}} {
				if tc.code == gitx.CodeDirtyWorktree {
					if args[0] == "publish" {
						f.publish("authorization_required")
					}
					f.write("edit", "unsaved")
				}
				status := f.git("status", "--porcelain")
				app, out, diag := newIsolatedApp(f.env, f.dir, &spyBrowser{}, &spyAuthService{})
				if tc.code == gitx.CodePushUnknown {
					app.Runner = &interruptedPush{Runner: app.Runner, mode: "before", cancel: func() {}}
				}
				code := ExecuteCommand(NewRootCommand(app), app, append(args, flags...))
				if code != 1 || strings.Contains(out.String()+diag.String(), "secret-example") ||
					f.git("rev-parse", "HEAD") != before || f.git("status", "--porcelain") != status {
					t.Fatalf("%v: unexpected exit or side effect: %d %s %s", flags, code, out, diag)
				}
				f.checkPublished(f.base, f.base, "draft", 0)
				if args[0] == "publish" {
					if err := os.Remove(filepath.Join(f.dir, "edit")); err != nil {
						t.Fatal(err)
					}
				}
				if tc.code == gitx.CodeGitCommand && strings.Contains(out.String()+diag.String(), "reported problem") != app.Flags.JSON {
					t.Fatalf("%v: incorrect save recovery: %s %s", flags, out, diag)
				}
				if app.Flags.JSON {
					assertJSONError(t, out.String(), args[0], tc.code, tc.message, tc.details)
					if machine != "" && machine != out.String() || !app.Flags.Verbose && diag.Len() != 0 {
						t.Fatalf("%v: unexpected JSON or stderr: %s %s", flags, out, diag)
					}
					machine = out.String()
					continue
				}
				if out.Len() != 0 || strings.Count(diag.String(), "Error: ") != 1 || strings.Count(diag.String(), tc.action) != 1 ||
					strings.Contains(diag.String(), diagnostic) != app.Flags.Verbose {
					t.Fatalf("%v: stdout %q, stderr %q", flags, out, diag)
				}
				if !app.Flags.Verbose {
					assertNoGitOrMiseJargon(t, diag.String())
				}
			}
		})
	}
}

func TestOnlineSaveGuidance(t *testing.T) {
	for _, tc := range []struct{ command, code, recovery, reason, action string }{
		{"publish", gitx.CodeAccessDenied, "Check your permission to publish.", "permission to save changes online", "pfly login"},
		{"share", gitx.CodePushRejected, "Check your connection.", "online changes were rejected", "Check your connection"},
		{"publish", gitx.CodePushUnknown, "Check the online revision and run pfly sync.", "whether your changes were saved online", "Check the online revision"},
		{"publish", gitx.CodeSyncRequired, "Run pfly sync and review your working version before publishing.", "Online changes need your review", "pfly sync"},
		{"share", gitx.CodeSyncRequired, "Run pfly sync, review the changes and run pfly share again.", "Online changes need your review", "pfly sync"},
	} {
		r := newDeploymentReport()
		r.Recovery = tc.recovery
		var diag bytes.Buffer
		err := r.render(output.New(output.Options{Stderr: &diag}), tc.command, NewError(tc.code, "Save failed."))
		if err == nil || strings.Count(diag.String(), "Error: ") != 1 || !strings.Contains(diag.String(), tc.reason) ||
			strings.Count(diag.String(), tc.action) != 1 || !strings.Contains(diag.String(), tc.recovery) {
			t.Errorf("%s %s: %s", tc.command, tc.code, diag.String())
		}
	}
}

func TestDoctorRemoteMainFailures(t *testing.T) {
	requireRealGitAndMise(t)
	env := isolatedToolEnv(t, t.TempDir())
	repo := createLocalFixtureRepo(t, env, "")
	origin := t.TempDir()
	runGitOrFail(t, env, origin, "init", "--bare", "--initial-branch=main")

	checkFailure := func(hint string, args ...string) {
		t.Helper()
		app, stdout, stderr := newIsolatedApp(env, repo, nil, nil)
		code := ExecuteCommand(NewRootCommand(app), app, append([]string{"doctor", "--json"}, args...))
		var report doctorJSONOutput
		if code == 0 || stderr.Len() > 0 || json.Unmarshal(stdout.Bytes(), &report) != nil || len(report.Checks) != 3 {
			t.Fatalf("doctor exit=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		check := report.Checks[1]
		if check.Name != doctor.CheckRemoteMain || check.Passed || !strings.Contains(check.Hint, hint) || report.Checks[2].Name != doctor.CheckMiseTOML {
			t.Fatalf("expected remote_main failure with %q and independent mise check, got %+v", hint, report.Checks)
		}
	}
	checkFailure("git remote add")
	runGitOrFail(t, env, repo, "remote", "add", "origin", origin)
	checkFailure("git push")
	runGitOrFail(t, env, repo, "push", "-u", "origin", "main")
	runGitOrFail(t, env, origin, "update-ref", "-d", "refs/heads/main")
	checkFailure("git push")
	runGitOrFail(t, env, repo, "rev-parse", "--verify", "origin/main")
	if refs := runGitOrFail(t, env, origin, "for-each-ref"); refs != "" {
		t.Fatalf("unexpected remote refs: %s", refs)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "FETCH_HEAD")); !os.IsNotExist(err) {
		t.Fatal("unexpected fetch")
	}
	app, stdout, _ := newIsolatedApp(env, repo, nil, nil)
	if code := ExecuteCommand(NewRootCommand(app), app, []string{"doctor"}); code == 0 || !strings.Contains(stdout.String(), "git push -u origin main") {
		t.Fatalf("missing human handoff remedy: %s", stdout)
	}
	runGitOrFail(t, env, repo, "remote", "set-url", "origin", filepath.Join(origin, "missing"))
	checkFailure("repository access")
	checkFailure("--timeout", "--timeout", "1ns")
}

func TestOpenPreviewRejectSourceFlagsBeforeSetup(t *testing.T) {
	dir := t.TempDir()
	for _, cmd := range [][]string{{"open", "site"}, {"preview"}, {"switch", "v2"}} {
		for _, flag := range []string{"--branch", "--tag", "--commit"} {
			spy := &spyAuthService{}
			app, stdout, stderr := newIsolatedApp(nil, dir, &spyBrowser{}, spy)
			if ExecuteCommand(NewRootCommand(app), app, append(cmd, flag, "v2")) == 0 || len(spy.loginCalls) != 0 {
				t.Fatalf("unexpected command execution: %v %s %s %s", cmd, flag, stdout, stderr)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Fatalf("unexpected files: %v %v", entries, err)
			}
		}
	}
}

func TestOpenEmptyClone(t *testing.T) {
	requireRealGitAndMise(t)
	env := isolatedToolEnv(t, t.TempDir())
	origin := filepath.Join(t.TempDir(), "empty.git")
	cwd := t.TempDir()
	runGitOrFail(t, env, cwd, "init", "--bare", "--initial-branch=main", origin)
	app, stdout, stderr := newIsolatedApp(env, cwd, nil, nil)
	code := ExecuteCommand(NewRootCommand(app), app, []string{"open", origin, "--json"})
	if code == 0 || !strings.Contains(stdout.String(), gitx.CodeUnbornHead) || !strings.Contains(stdout.String(), "pfly init") {
		t.Fatalf("open exit=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	if branch := runGitOrFail(t, env, filepath.Join(cwd, "empty"), "symbolic-ref", "--short", "HEAD"); branch != "main" {
		t.Fatalf("empty clone switched to %s", branch)
	}
}
