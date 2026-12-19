package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reidransom/pfly-cli/internal/bootstrap"
	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

type recordedCall struct {
	Name  string
	Args  []string
	Env   []string
	Stdin string
}

type fakeRunner struct {
	mu      sync.Mutex
	paths   map[string]string
	calls   []recordedCall
	handler func(spec execx.Spec, call recordedCall) (execx.Result, error)
}

func newFakeRunner(paths map[string]string, handler func(spec execx.Spec, call recordedCall) (execx.Result, error)) *fakeRunner {
	cloned := make(map[string]string, len(paths))
	for k, v := range paths {
		cloned[k] = v
	}
	return &fakeRunner{
		paths:   cloned,
		handler: handler,
	}
}

func (f *fakeRunner) LookPath(file string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.paths[file]; ok && p != "" {
		return p, nil
	}
	return "", &exec.Error{Name: file, Err: exec.ErrNotFound}
}

func (f *fakeRunner) Run(_ context.Context, spec execx.Spec) (execx.Result, error) {
	var stdinText string
	if spec.Stdin != nil {
		b, _ := io.ReadAll(spec.Stdin)
		stdinText = string(b)
	}
	call := recordedCall{
		Name:  spec.Name,
		Args:  slices.Clone(spec.Args),
		Env:   slices.Clone(spec.Env),
		Stdin: stdinText,
	}

	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()

	if f.handler == nil {
		return execx.Result{}, nil
	}
	return f.handler(spec, call)
}

func (f *fakeRunner) Calls() []recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedCall, len(f.calls))
	copy(out, f.calls)
	return out
}

type fakeBootstrapper struct {
	baseTools       bootstrap.BaseTools
	baseErr         error
	authHelperRes   bootstrap.AuthHelperResult
	authHelperErr   error
	effectiveEnv    []string
	baseCalls       int
	authHelperCalls []string
}

func (f *fakeBootstrapper) EnsureBaseTools(_ context.Context) (bootstrap.BaseTools, error) {
	f.baseCalls++
	return f.baseTools, f.baseErr
}

func (f *fakeBootstrapper) EnsureR2wareAuthHelper(_ context.Context, origin string) (bootstrap.AuthHelperResult, error) {
	f.authHelperCalls = append(f.authHelperCalls, origin)
	res := f.authHelperRes
	if res.Origin == "" {
		res.Origin = origin
	}
	return res, f.authHelperErr
}

func (f *fakeBootstrapper) EffectiveEnv() []string {
	out := make([]string, len(f.effectiveEnv))
	copy(out, f.effectiveEnv)
	return out
}

func TestShouldDisableBrowser(t *testing.T) {
	tests := []struct {
		name          string
		goos          string
		env           []string
		headlessFlag  bool
		noBrowserFlag bool
		want          bool
	}{
		{
			name: "linux with DISPLAY allows browser",
			goos: "linux",
			env:  []string{"DISPLAY=:0"},
			want: false,
		},
		{
			name: "linux with WAYLAND_DISPLAY allows browser",
			goos: "linux",
			env:  []string{"WAYLAND_DISPLAY=wayland-0"},
			want: false,
		},
		{
			name: "headless linux without DISPLAY or WAYLAND_DISPLAY disables browser",
			goos: "linux",
			env:  []string{"HOME=/home/alice"},
			want: true,
		},
		{
			name: "darwin without DISPLAY still allows browser",
			goos: "darwin",
			env:  []string{"HOME=/Users/alice"},
			want: false,
		},
		{
			name:         "explicit --headless disables browser",
			goos:         "darwin",
			env:          []string{"HOME=/Users/alice"},
			headlessFlag: true,
			want:         true,
		},
		{
			name:          "explicit --no-browser disables browser",
			goos:          "linux",
			env:           []string{"DISPLAY=:0"},
			noBrowserFlag: true,
			want:          true,
		},
		{
			name: "R2WARE_GIT_NO_BROWSER=1 disables browser",
			goos: "linux",
			env:  []string{"DISPLAY=:0", "R2WARE_GIT_NO_BROWSER=1"},
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ShouldDisableBrowser(tc.goos, tc.env, tc.headlessFlag, tc.noBrowserFlag)
			if got != tc.want {
				t.Errorf("ShouldDisableBrowser() = %v, want %v", got, tc.want)
			}
		})
	}
}

const signedInResponse = `{"signed_in":true}` + "\n"

func TestLoginBrowserAndHeadlessFlowsAndSecretRedaction(t *testing.T) {
	const (
		r2TokenSecret = "r2g_super_secret_access_token_12345"
		opaqueSecret  = "opaque-non-prefixed-password-998877"
		approvalLine  = "Approve this Git sign-in in your browser using code: ABCD-EFGH"
	)

	tests := []struct {
		name         string
		goos         string
		env          []string
		opts         LoginOptions
		helperSecret string
		wantOrigin   string
		wantHeadless bool
		wantScope    string
	}{
		{
			name:         "browser mode on desktop linux omits R2WARE_GIT_NO_BROWSER",
			goos:         "linux",
			env:          []string{"DISPLAY=:0", "PATH=/usr/bin"},
			opts:         LoginOptions{Origin: ""},
			helperSecret: r2TokenSecret,
			wantOrigin:   "https://r2ware.dev",
			wantHeadless: false,
			wantScope:    ScopePreview,
		},
		{
			name:         "headless flag sets R2WARE_GIT_NO_BROWSER=1 and suppresses opaque diagnostics",
			goos:         "darwin",
			env:          []string{"PATH=/usr/bin"},
			opts:         LoginOptions{Origin: "https://r2ware.dev/git/expfly.git", Headless: true},
			helperSecret: opaqueSecret,
			wantOrigin:   "https://r2ware.dev",
			wantHeadless: true,
			wantScope:    ScopePublish,
		},
		{
			name:         "no-browser flag sets R2WARE_GIT_NO_BROWSER=1",
			goos:         "linux",
			env:          []string{"WAYLAND_DISPLAY=wayland-1", "PATH=/usr/bin"},
			opts:         LoginOptions{Origin: "http://127.0.0.1:3000/site", NoBrowser: true},
			helperSecret: r2TokenSecret,
			wantOrigin:   "http://127.0.0.1:3000",
			wantHeadless: true,
			wantScope:    ScopePreview,
		},
		{
			name:         "headless linux without display sets R2WARE_GIT_NO_BROWSER=1 automatically",
			goos:         "linux",
			env:          []string{"PATH=/usr/bin"},
			opts:         LoginOptions{},
			helperSecret: r2TokenSecret,
			wantOrigin:   "https://r2ware.dev",
			wantHeadless: true,
			wantScope:    ScopePreview,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			storePath := filepath.Join(tmp, "state", "pfly", "auth.json")
			helperPath := "/home/test/.local/share/mise/shims/git-credential-r2ware"
			gitPath := "/usr/bin/git"

			gitCfg := map[string]string{}
			approvalLink := tc.wantOrigin + "/auth/git/approve#ABCD-EFGH"
			var signInCall recordedCall

			runner := newFakeRunner(map[string]string{
				credentialHelperBinary: helperPath,
				"git":                  gitPath,
			}, func(spec execx.Spec, call recordedCall) (execx.Result, error) {
				switch {
				case call.Name == helperPath && slices.Equal(call.Args, []string{"sign-in", "--json", tc.wantOrigin}):
					signInCall = call
					if spec.Stdin != nil || spec.CaptureLimit <= 0 || spec.StderrWriter == nil {
						t.Fatal("expected bounded sign-in without stdin and with streamed instructions")
					}
					stderrMsg := tc.helperSecret + "\n" + approvalLine + "\n" + approvalLink + "\n"
					_, _ = io.WriteString(spec.StderrWriter, stderrMsg)
					return execx.Result{Stdout: signedInResponse, Stderr: stderrMsg}, nil

				case call.Name == helperPath && slices.Equal(call.Args, []string{"whoami", "--json", tc.wantOrigin}):
					return execx.Result{
						Stdout: fmt.Sprintf(`{"origin":%q,"name":"Reid Ransom","email":"reid@example.com","scope":%q}`+"\n", tc.wantOrigin, tc.wantScope),
					}, nil

				case call.Name == gitPath && len(call.Args) == 4 && call.Args[0] == "config" && call.Args[1] == "--global" && call.Args[2] == "--get":
					val, ok := gitCfg[call.Args[3]]
					if !ok {
						return execx.Result{ExitCode: 1}, errors.New("exit status 1")
					}
					return execx.Result{Stdout: val + "\n"}, nil

				case call.Name == gitPath && len(call.Args) == 4 && call.Args[0] == "config" && call.Args[1] == "--global":
					gitCfg[call.Args[2]] = call.Args[3]
					return execx.Result{}, nil

				default:
					return execx.Result{ExitCode: 1}, fmt.Errorf("unexpected command: %s %v", call.Name, call.Args)
				}
			})

			bs := &fakeBootstrapper{
				baseTools:     bootstrap.BaseTools{MisePath: "/usr/local/bin/mise", GitPath: gitPath},
				authHelperRes: bootstrap.AuthHelperResult{Origin: tc.wantOrigin, HelperPath: helperPath},
				effectiveEnv:  tc.env,
			}

			var stdout, stderr bytes.Buffer
			printer := output.New(output.Options{
				Stdout:  &stdout,
				Stderr:  &stderr,
				Verbose: true,
			})

			fixedNow := time.Date(2026, 12, 10, 16, 0, 0, 0, time.UTC)
			mgr := New(Options{
				Runner:       runner,
				Printer:      printer,
				Bootstrapper: bs,
				Store:        NewStore(storePath),
				GOOS:         tc.goos,
				Env:          tc.env,
				Now:          func() time.Time { return fixedNow },
			})

			res, err := mgr.Login(context.Background(), tc.opts)
			if err != nil {
				t.Fatalf("Login() error: %v", err)
			}

			if bs.baseCalls != 1 {
				t.Errorf("EnsureBaseTools calls = %d, want 1", bs.baseCalls)
			}
			if !slices.Equal(bs.authHelperCalls, []string{tc.wantOrigin}) {
				t.Errorf("EnsureR2wareAuthHelper calls = %v, want [%s]", bs.authHelperCalls, tc.wantOrigin)
			}
			if signInCall.Name != helperPath {
				t.Fatal("expected sign-in to be called")
			}

			noBrowserVal, hasNoBrowser := execx.EnvValue(signInCall.Env, envNoBrowser)
			if tc.wantHeadless {
				if !hasNoBrowser || noBrowserVal != "1" {
					t.Errorf("expected R2WARE_GIT_NO_BROWSER=1 in env, got (%q, %v)", noBrowserVal, hasNoBrowser)
				}
			} else {
				if hasNoBrowser && noBrowserVal == "1" {
					t.Errorf("expected browser mode without R2WARE_GIT_NO_BROWSER=1, got env %v", signInCall.Env)
				}
			}

			if res.Origin != tc.wantOrigin || res.Scope != tc.wantScope || res.Headless != tc.wantHeadless {
				t.Errorf("unexpected LoginResult: %+v", res)
			}
			if !res.WhoamiSupported || !res.GitAuthorConfigured {
				t.Errorf("expected WhoamiSupported and GitAuthorConfigured true: %+v", res)
			}
			if gitCfg["user.name"] != "Reid Ransom" || gitCfg["user.email"] != "reid@example.com" {
				t.Errorf("git global authorship = %+v", gitCfg)
			}

			// Approval instructions must be surfaced on stderr.
			if strings.Count(stderr.String(), approvalLine) != 1 || strings.Count(stderr.String(), approvalLink) != 1 {
				t.Errorf("stderr missing approval instructions: %q", stderr.String())
			}

			// The helper diagnostic must never appear in stdout, stderr, or auth.json.
			rawStore, err := os.ReadFile(storePath)
			if err != nil {
				t.Fatalf("read auth.json: %v", err)
			}
			for label, content := range map[string]string{
				"stdout":    stdout.String(),
				"stderr":    stderr.String(),
				"auth.json": string(rawStore),
			} {
				if strings.Contains(content, tc.helperSecret) {
					t.Errorf("%s leaked helper diagnostic: %q", label, content)
				}
			}
		})
	}
}

func TestLoginGitAuthorshipPrecedenceAndNoSilentOverwrite(t *testing.T) {
	tests := []struct {
		name           string
		existingName   string
		existingEmail  string
		whoamiName     string
		whoamiEmail    string
		whoamiScope    string
		optsName       string
		optsEmail      string
		wantGitName    string
		wantGitEmail   string
		wantStoreName  string
		wantStoreEmail string
		wantConfigured bool
	}{
		{
			name:           "populates unset git authorship from whoami",
			whoamiName:     "Reid Ransom",
			whoamiEmail:    "reid@example.com",
			whoamiScope:    "preview",
			wantGitName:    "Reid Ransom",
			wantGitEmail:   "reid@example.com",
			wantStoreName:  "Reid Ransom",
			wantStoreEmail: "reid@example.com",
			wantConfigured: true,
		},
		{
			name:           "preserves existing custom git authorship without overwriting",
			existingName:   "Custom Author",
			existingEmail:  "custom@example.com",
			whoamiName:     "Dash Name",
			whoamiEmail:    "dash@example.com",
			whoamiScope:    "publish",
			wantGitName:    "Custom Author",
			wantGitEmail:   "custom@example.com",
			wantStoreName:  "Dash Name",
			wantStoreEmail: "dash@example.com",
			wantConfigured: false,
		},
		{
			name:           "fills only missing git authorship field while preserving existing one",
			existingName:   "Custom Author",
			existingEmail:  "",
			whoamiName:     "Dash Name",
			whoamiEmail:    "dash@example.com",
			whoamiScope:    "preview",
			wantGitName:    "Custom Author",
			wantGitEmail:   "dash@example.com",
			wantStoreName:  "Dash Name",
			wantStoreEmail: "dash@example.com",
			wantConfigured: true,
		},
		{
			name:           "explicit --name and --email override existing global git authorship",
			existingName:   "Old Name",
			existingEmail:  "old@example.com",
			whoamiName:     "Dash Name",
			whoamiEmail:    "dash@example.com",
			whoamiScope:    "publish",
			optsName:       "Explicit Name",
			optsEmail:      "explicit@example.com",
			wantGitName:    "Explicit Name",
			wantGitEmail:   "explicit@example.com",
			wantStoreName:  "Explicit Name",
			wantStoreEmail: "explicit@example.com",
			wantConfigured: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			storePath := filepath.Join(tmp, "auth.json")
			helperPath := "/bin/git-credential-r2ware"
			gitPath := "/usr/bin/git"

			gitCfg := map[string]string{}
			if tc.existingName != "" {
				gitCfg["user.name"] = tc.existingName
			}
			if tc.existingEmail != "" {
				gitCfg["user.email"] = tc.existingEmail
			}

			var writeKeys []string
			runner := newFakeRunner(nil, func(_ execx.Spec, call recordedCall) (execx.Result, error) {
				switch {
				case call.Name == helperPath && slices.Equal(call.Args, []string{"sign-in", "--json", DefaultOrigin}):
					return execx.Result{Stdout: signedInResponse}, nil
				case call.Name == helperPath && len(call.Args) == 3 && call.Args[0] == "whoami":
					return execx.Result{
						Stdout: fmt.Sprintf(`{"origin":"https://r2ware.dev","name":%q,"email":%q,"scope":%q}`, tc.whoamiName, tc.whoamiEmail, tc.whoamiScope),
					}, nil
				case call.Name == gitPath && len(call.Args) == 4 && call.Args[2] == "--get":
					val, ok := gitCfg[call.Args[3]]
					if !ok {
						return execx.Result{ExitCode: 1}, errors.New("exit status 1")
					}
					return execx.Result{Stdout: val + "\n"}, nil
				case call.Name == gitPath && len(call.Args) == 4 && call.Args[0] == "config" && call.Args[1] == "--global":
					writeKeys = append(writeKeys, call.Args[2])
					gitCfg[call.Args[2]] = call.Args[3]
					return execx.Result{}, nil
				default:
					return execx.Result{ExitCode: 1}, fmt.Errorf("unexpected call: %s %v", call.Name, call.Args)
				}
			})

			mgr := New(Options{
				Runner: runner,
				Bootstrapper: &fakeBootstrapper{
					baseTools:     bootstrap.BaseTools{GitPath: gitPath},
					authHelperRes: bootstrap.AuthHelperResult{Origin: DefaultOrigin, HelperPath: helperPath},
					effectiveEnv:  []string{"DISPLAY=:0"},
				},
				Store: NewStore(storePath),
				GOOS:  "linux",
			})

			res, err := mgr.Login(context.Background(), LoginOptions{
				Name:  tc.optsName,
				Email: tc.optsEmail,
			})
			if err != nil {
				t.Fatalf("Login() error: %v", err)
			}

			if gitCfg["user.name"] != tc.wantGitName {
				t.Errorf("git user.name = %q, want %q", gitCfg["user.name"], tc.wantGitName)
			}
			if gitCfg["user.email"] != tc.wantGitEmail {
				t.Errorf("git user.email = %q, want %q", gitCfg["user.email"], tc.wantGitEmail)
			}
			if res.GitAuthorConfigured != tc.wantConfigured {
				t.Errorf("GitAuthorConfigured = %v, want %v (writes=%v)", res.GitAuthorConfigured, tc.wantConfigured, writeKeys)
			}
			if !tc.wantConfigured && len(writeKeys) > 0 {
				t.Errorf("expected zero git config writes, got %v", writeKeys)
			}

			acct, ok, err := NewStore(storePath).Get(DefaultOrigin)
			if err != nil || !ok {
				t.Fatalf("store.Get() = (%+v, %v, %v)", acct, ok, err)
			}
			if acct.Name != tc.wantStoreName || acct.Email != tc.wantStoreEmail || acct.Scope != tc.whoamiScope {
				t.Errorf("stored account = %+v, want name=%q email=%q scope=%q", acct, tc.wantStoreName, tc.wantStoreEmail, tc.whoamiScope)
			}
		})
	}
}

func TestLoginGracefulFallbackWhenWhoamiUnsupported(t *testing.T) {
	tests := []struct {
		name         string
		whoamiRes    execx.Result
		whoamiErr    error
		existingName string
		existingMail string
		flagName     string
		flagEmail    string
		wantName     string
		wantEmail    string
		wantGitName  string
		wantGitEmail string
	}{
		{
			name:         "unknown subcommand error falls back to existing git config",
			whoamiRes:    execx.Result{Stderr: "unknown command: whoami private-diagnostic\n", ExitCode: 2},
			whoamiErr:    errors.New("private-diagnostic"),
			existingName: "Existing User",
			existingMail: "existing@example.com",
			wantName:     "Existing User",
			wantEmail:    "existing@example.com",
			wantGitName:  "Existing User",
			wantGitEmail: "existing@example.com",
		},
		{
			name:         "empty stdout exit 0 falls back to explicit flags and writes git config",
			whoamiRes:    execx.Result{Stdout: "", ExitCode: 0},
			whoamiErr:    nil,
			flagName:     "Flag User",
			flagEmail:    "flag@example.com",
			wantName:     "Flag User",
			wantEmail:    "flag@example.com",
			wantGitName:  "Flag User",
			wantGitEmail: "flag@example.com",
		},
		{
			name:      "non-JSON usage text falls back cleanly with empty identity",
			whoamiRes: execx.Result{Stdout: "private-diagnostic\n"},
		},
		{
			name:      "identity for a different origin is ignored",
			whoamiRes: execx.Result{Stdout: `{"origin":"https://other.example","name":"private-diagnostic","scope":"publish"}`},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			storePath := filepath.Join(tmp, "auth.json")
			helperPath := "/bin/git-credential-r2ware"
			gitPath := "/usr/bin/git"

			gitCfg := map[string]string{}
			if tc.existingName != "" {
				gitCfg["user.name"] = tc.existingName
			}
			if tc.existingMail != "" {
				gitCfg["user.email"] = tc.existingMail
			}

			runner := newFakeRunner(nil, func(_ execx.Spec, call recordedCall) (execx.Result, error) {
				switch {
				case call.Name == helperPath && slices.Equal(call.Args, []string{"sign-in", "--json", DefaultOrigin}):
					return execx.Result{Stdout: signedInResponse}, nil
				case call.Name == helperPath && len(call.Args) == 3 && call.Args[0] == "whoami":
					return tc.whoamiRes, tc.whoamiErr
				case call.Name == gitPath && len(call.Args) == 4 && call.Args[2] == "--get":
					val, ok := gitCfg[call.Args[3]]
					if !ok {
						return execx.Result{ExitCode: 1}, errors.New("exit status 1")
					}
					return execx.Result{Stdout: val + "\n"}, nil
				case call.Name == gitPath && len(call.Args) == 4 && call.Args[0] == "config" && call.Args[1] == "--global":
					gitCfg[call.Args[2]] = call.Args[3]
					return execx.Result{}, nil
				default:
					return execx.Result{ExitCode: 1}, fmt.Errorf("unexpected call: %s %v", call.Name, call.Args)
				}
			})

			var stderr bytes.Buffer
			printer := output.New(output.Options{
				Stdout:  io.Discard,
				Stderr:  &stderr,
				Verbose: true,
			})

			mgr := New(Options{
				Runner:  runner,
				Printer: printer,
				Bootstrapper: &fakeBootstrapper{
					baseTools:     bootstrap.BaseTools{GitPath: gitPath},
					authHelperRes: bootstrap.AuthHelperResult{Origin: DefaultOrigin, HelperPath: helperPath},
					effectiveEnv:  []string{"DISPLAY=:0"},
				},
				Store: NewStore(storePath),
				GOOS:  "linux",
			})

			res, err := mgr.Login(context.Background(), LoginOptions{
				Name:  tc.flagName,
				Email: tc.flagEmail,
			})
			if err != nil {
				t.Fatalf("Login() error: %v", err)
			}

			if res.WhoamiSupported {
				t.Errorf("expected WhoamiSupported = false")
			}
			if res.Scope != ScopeUnknown {
				t.Errorf("Scope = %q, want %q", res.Scope, ScopeUnknown)
			}
			if res.Name != tc.wantName || res.Email != tc.wantEmail {
				t.Errorf("identity = (%q, %q), want (%q, %q)", res.Name, res.Email, tc.wantName, tc.wantEmail)
			}
			if gitCfg["user.name"] != tc.wantGitName || gitCfg["user.email"] != tc.wantGitEmail {
				t.Errorf("git config = (%q, %q), want (%q, %q)", gitCfg["user.name"], gitCfg["user.email"], tc.wantGitName, tc.wantGitEmail)
			}
			if !strings.Contains(stderr.String(), "[verbose]") || !strings.Contains(stderr.String(), "whoami") {
				t.Errorf("expected verbose diagnostic about whoami fallback, got %q", stderr.String())
			}

			if strings.Contains(stderr.String(), "private-diagnostic") {
				t.Fatal("whoami leaked helper diagnostic")
			}

			acct, ok, err := NewStore(storePath).Get(DefaultOrigin)
			if err != nil || !ok {
				t.Fatalf("expected account saved in auth.json, got (%+v, %v, %v)", acct, ok, err)
			}
			if acct.Scope != ScopeUnknown {
				t.Errorf("stored scope = %q, want %q", acct.Scope, ScopeUnknown)
			}
		})
	}
}

func TestLoginRequiresExactSignInReceipt(t *testing.T) {
	for _, tc := range []struct {
		name string
		res  execx.Result
		err  error
	}{
		{"unsupported", execx.Result{}, nil},
		{"bad status", execx.Result{Stdout: signedInResponse, ExitCode: 1}, nil},
		{"failed", execx.Result{Stdout: signedInResponse}, errors.New("private-diagnostic")},
		{"truncated", execx.Result{Stdout: signedInResponse, StdoutTruncated: true}, nil},
		{"negative", execx.Result{Stdout: "{\"signed_in\":false}\n"}, nil},
		{"missing newline", execx.Result{Stdout: strings.TrimSpace(signedInResponse)}, nil},
		{"duplicate", execx.Result{Stdout: "{\"signed_in\":true,\"signed_in\":true}\n"}, nil},
		{"extra key", execx.Result{Stdout: "{\"signed_in\":true,\"unexpected\":\"private-diagnostic\"}\n"}, nil},
		{"extra object", execx.Result{Stdout: signedInResponse + signedInResponse}, nil},
		{"wrong protocol", execx.Result{Stdout: "password=private-diagnostic\n"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, diag bytes.Buffer
			storePath := filepath.Join(t.TempDir(), "auth.json")
			runner := newFakeRunner(nil, func(spec execx.Spec, call recordedCall) (execx.Result, error) {
				if call.Name != credentialHelperBinary || !slices.Equal(call.Args, []string{"sign-in", "--json", DefaultOrigin}) || spec.Stdin != nil {
					t.Fatalf("unexpected command: %s %v", call.Name, call.Args)
				}
				res := tc.res
				res.Stderr = "private-diagnostic\n"
				_, _ = io.WriteString(spec.StderrWriter, res.Stderr)
				return res, tc.err
			})
			mgr := New(Options{
				Runner:       runner,
				Printer:      output.New(output.Options{Stdout: &out, Stderr: &diag, Verbose: true, JSON: true}),
				Bootstrapper: &fakeBootstrapper{},
				Store:        NewStore(storePath),
			})
			_, err := mgr.Login(t.Context(), LoginOptions{})
			if err == nil || len(runner.Calls()) != 1 {
				t.Fatalf("expected one failed sign-in, got %v (calls: %d)", err, len(runner.Calls()))
			}
			if strings.Contains(err.Error()+out.String()+diag.String(), "private-diagnostic") {
				t.Fatal("helper output or error leaked")
			}
			if _, err := os.Stat(storePath); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("saved account after failed sign-in")
			}
		})
	}
}

func TestSignInNoticeOnlyShowsMatchingDevicePrompt(t *testing.T) {
	const prompt = "Approve this Git sign-in in your browser using code: ABCD-EFGH\n"
	const link = "https://r2ware.dev:8443/auth/git/approve#ABCD-EFGH"
	var diag bytes.Buffer
	w := &signInNotice{
		printer: output.New(output.Options{Stderr: &diag, JSON: true}),
		prefix:  "https://r2ware.dev:8443/auth/git/approve#",
	}
	for _, input := range []string{
		"arbitrary diagnostic\n", link + "\n", prompt + "https://evil.example/auth/git/approve#ABCD-EFGH\n",
		prompt + "https://r2ware.dev/auth/git/approve#ABCD-EFGH\n",
		prompt + "https://r2ware.dev:8443/auth/git/approve#WXYZ-2345\n",
		prompt + "diagnostic\n" + link + "\n", prompt + link + "?private\n",
		strings.ReplaceAll(prompt+link+"\n", "ABCD-EFGH", "bad-code"),
		prompt + link + strings.Repeat("x", 1<<18) + "\n",
	} {
		_, _ = io.WriteString(w, input)
		if diag.Len() != 0 {
			t.Fatalf("displayed unsafe notice: %s", diag.String())
		}
	}
	for _, fragment := range []string{prompt[:8], prompt[8:] + link[:11], link[11:] + "\n", prompt + link + "\n"} {
		_, _ = io.WriteString(w, fragment)
	}
	if diag.String() != prompt+link+"\n" {
		t.Fatalf("unexpected prompt: %q", diag.String())
	}
}

func TestLogoutSignOutAndIdempotency(t *testing.T) {
	tmp := t.TempDir()
	storePath := filepath.Join(tmp, "state", "pfly", "auth.json")
	store := NewStore(storePath)

	if err := store.Upsert("https://r2ware.dev", Account{
		Name:      "Reid",
		Email:     "reid@example.com",
		Scope:     ScopePreview,
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed auth.json: %v", err)
	}
	if err := store.Upsert("http://127.0.0.1:3000", Account{
		Name:      "Local",
		Email:     "local@example.com",
		Scope:     ScopePublish,
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed second origin: %v", err)
	}

	helperPath := "/home/alice/.local/share/mise/shims/git-credential-r2ware"
	var signOutCalls int
	runner := newFakeRunner(map[string]string{
		credentialHelperBinary: helperPath,
	}, func(_ execx.Spec, call recordedCall) (execx.Result, error) {
		if call.Name == helperPath && slices.Equal(call.Args, []string{"sign-out", "https://r2ware.dev"}) {
			signOutCalls++
			return execx.Result{}, nil
		}
		return execx.Result{ExitCode: 1}, fmt.Errorf("unexpected call: %s %v", call.Name, call.Args)
	})

	mgr := New(Options{
		Runner: runner,
		Bootstrapper: &fakeBootstrapper{
			effectiveEnv: []string{"PATH=/usr/bin"},
		},
		Store: store,
		GOOS:  "linux",
	})

	// First logout removes entry and invokes sign-out.
	res1, err := mgr.Logout(context.Background(), "HTTPS://R2WARE.DEV/git/site.git")
	if err != nil {
		t.Fatalf("first Logout() error: %v", err)
	}
	if res1.Origin != "https://r2ware.dev" || !res1.HelperInvoked || !res1.AccountFound {
		t.Errorf("unexpected first LogoutResult: %+v", res1)
	}
	if signOutCalls != 1 {
		t.Errorf("sign-out calls = %d, want 1", signOutCalls)
	}

	// Verify origin removed while other origin preserved.
	if _, exists, err := store.Get("https://r2ware.dev"); err != nil || exists {
		t.Errorf("expected https://r2ware.dev removed, got exists=%v err=%v", exists, err)
	}
	if _, exists, err := store.Get("http://127.0.0.1:3000"); err != nil || !exists {
		t.Errorf("expected other origin preserved, got exists=%v err=%v", exists, err)
	}

	// Second logout succeeds idempotently when already signed out.
	res2, err := mgr.Logout(context.Background(), "")
	if err != nil {
		t.Fatalf("second Logout() error: %v", err)
	}
	if !res2.HelperInvoked || res2.AccountFound {
		t.Errorf("unexpected second LogoutResult: %+v", res2)
	}
	if signOutCalls != 2 {
		t.Errorf("sign-out calls = %d, want 2", signOutCalls)
	}
}

func TestLogoutSucceedsWhenHelperMissing(t *testing.T) {
	tmp := t.TempDir()
	store := NewStore(filepath.Join(tmp, "auth.json"))
	if err := store.Upsert(DefaultOrigin, Account{Name: "Reid", Scope: ScopePreview, UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatalf("seed store: %v", err)
	}

	runner := newFakeRunner(map[string]string{}, nil)
	mgr := New(Options{
		Runner: runner,
		Bootstrapper: &fakeBootstrapper{
			effectiveEnv: []string{"PATH=/empty"},
		},
		Store: store,
	})

	res, err := mgr.Logout(context.Background(), DefaultOrigin)
	if err != nil {
		t.Fatalf("Logout() error when helper missing: %v", err)
	}
	if res.HelperInvoked {
		t.Errorf("expected HelperInvoked = false when helper is missing")
	}
	if !res.AccountFound {
		t.Errorf("expected AccountFound = true")
	}
	if _, exists, _ := store.Get(DefaultOrigin); exists {
		t.Errorf("expected origin removed from auth.json")
	}
}

func TestLoginWithRealGitGlobalConfig(t *testing.T) {
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed on test host")
	}

	tmp := t.TempDir()
	globalGitConfig := filepath.Join(tmp, "gitconfig")
	localBin := filepath.Join(tmp, ".local", "bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatalf("mkdir local bin: %v", err)
	}

	// Fake mise binary that reports version.
	miseBin := filepath.Join(localBin, "mise")
	if err := os.WriteFile(miseBin, []byte("#!/bin/sh\necho '2026.3.0'\n"), 0o755); err != nil {
		t.Fatalf("write fake mise: %v", err)
	}

	// Record the helper actions so only the separate Git operation may use get.
	helperBin := filepath.Join(localBin, credentialHelperBinary)
	helperScript := `#!/bin/sh
set -eu
echo "$*" >>"$HOME/actions"
case "$1" in
  sign-in)
    if read -r input; then exit 1; fi
    echo "private-diagnostic" >&2
    echo "Approve this Git sign-in in your browser using code: WXYZ-2345" >&2
    echo "https://login.test/auth/git/approve#WXYZ-2345" >&2
    echo '{"signed_in":true}'
    ;;
  whoami)
    echo '{"origin":"https://login.test","name":"Alice Owner","email":"alice@example.com","scope":"publish"}'
    ;;
  get)
    cat >/dev/null
    echo "username=r2ware"
    echo "password=r2g_real_subprocess_secret_42"
    ;;
  sign-out)
    exit 0
    ;;
  *)
    exit 2
    ;;
esac
`
	if err := os.WriteFile(helperBin, []byte(helperScript), 0o755); err != nil {
		t.Fatalf("write fake helper: %v", err)
	}

	env := []string{
		"HOME=" + tmp,
		"XDG_STATE_HOME=" + filepath.Join(tmp, "xdg-state"),
		"PATH=" + localBin + string(os.PathListSeparator) + filepath.Dir(gitBin),
		"GIT_CONFIG_GLOBAL=" + globalGitConfig,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
	}

	var stdout, stderr bytes.Buffer
	printer := output.New(output.Options{
		Stdout:  &stdout,
		Stderr:  &stderr,
		Verbose: true,
	})

	mgr := New(Options{
		Runner:  execx.NewOSRunner(env),
		Printer: printer,
		GOOS:    "linux",
		Env:     env,
	})

	const origin = "https://login.test"
	res, err := mgr.Login(t.Context(), LoginOptions{Origin: origin, Headless: true})
	if err != nil {
		t.Fatalf("Login() with real git error: %v", err)
	}
	if res.Name != "Alice Owner" || res.Email != "alice@example.com" || res.Scope != ScopePublish {
		t.Errorf("unexpected LoginResult: %+v", res)
	}

	checkActions := func(want string) {
		t.Helper()
		got, err := os.ReadFile(filepath.Join(tmp, "actions"))
		if err != nil || string(got) != want {
			t.Fatalf("unexpected helper calls: %q, error %v", got, err)
		}
	}
	const signInCalls = "sign-in --json https://login.test\nwhoami --json https://login.test\n"
	checkActions(signInCalls)
	if !strings.Contains(stderr.String(), origin+"/auth/git/approve#WXYZ-2345") || strings.Contains(stderr.String(), "private-diagnostic") {
		t.Fatalf("unexpected sign-in instructions: %q", stderr.String())
	}

	// Verify real git config recorded user.name, user.email, and credential helper.
	readGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(gitBin, args...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	if got := readGit("config", "--global", "--get", "user.name"); got != "Alice Owner" {
		t.Errorf("real git user.name = %q, want Alice Owner", got)
	}
	if got := readGit("config", "--global", "--get", "user.email"); got != "alice@example.com" {
		t.Errorf("real git user.email = %q, want alice@example.com", got)
	}

	// Exercise Git's helper lookup without contacting any server. Discard
	// the synthetic credential and check only the recorded action.
	fill := exec.CommandContext(t.Context(), gitBin, "credential", "fill")
	fill.Dir, fill.Env = tmp, env
	fill.Stdin = strings.NewReader("url=" + origin + "/git/example.git\n\n")
	if err := fill.Run(); err != nil {
		t.Fatalf("git credential fill failed: %v", err)
	}
	checkActions(signInCalls + "get\n")

	// Verify auth.json contains no secret or diagnostic.
	rawStore, err := os.ReadFile(res.AuthStorePath)
	if err != nil {
		t.Fatalf("read auth.json: %v", err)
	}
	if strings.Contains(string(rawStore), "private-diagnostic") ||
		strings.Contains(string(rawStore), "r2g_real_subprocess_secret_42") ||
		strings.Contains(stderr.String(), "r2g_real_subprocess_secret_42") ||
		strings.Contains(stdout.String(), "r2g_real_subprocess_secret_42") {
		t.Fatalf("secret leaked in outputs or auth.json")
	}

	// Logout twice succeeds idempotently.
	if _, err := mgr.Logout(t.Context(), origin); err != nil {
		t.Fatalf("first Logout() error: %v", err)
	}
	if _, err := mgr.Logout(t.Context(), origin); err != nil {
		t.Fatalf("second Logout() error: %v", err)
	}
	checkActions(signInCalls + "get\nsign-out https://login.test\nsign-out https://login.test\n")
}
