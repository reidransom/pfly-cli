package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

type fakeFileInfo struct {
	name string
	mode os.FileMode
	dir  bool
}

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return 0 }
func (f fakeFileInfo) Mode() os.FileMode  { return f.mode }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return f.dir }
func (f fakeFileInfo) Sys() any           { return nil }

type recordedCall struct {
	Name  string
	Args  []string
	Dir   string
	Env   []string
	Stdin string
}

type fakeRunner struct {
	mu      sync.Mutex
	paths   map[string]string
	calls   []recordedCall
	handler func(call recordedCall) (execx.Result, error)
}

func newFakeRunner(paths map[string]string, handler func(call recordedCall) (execx.Result, error)) *fakeRunner {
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

func (f *fakeRunner) SetPath(file, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if path == "" {
		delete(f.paths, file)
		return
	}
	f.paths[file] = path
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
		Dir:   spec.Dir,
		Env:   slices.Clone(spec.Env),
		Stdin: stdinText,
	}

	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()

	if f.handler == nil {
		return execx.Result{}, nil
	}
	return f.handler(call)
}

func (f *fakeRunner) Calls() []recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func fakeStatMap(files map[string]fakeFileInfo) func(string) (os.FileInfo, error) {
	return func(path string) (os.FileInfo, error) {
		if info, ok := files[filepath.Clean(path)]; ok {
			return info, nil
		}
		return nil, os.ErrNotExist
	}
}

func TestEnsureBaseTools(t *testing.T) {
	const testInstallerScript = "#!/bin/sh\necho fake-mise-installer\n"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, testInstallerScript)
	}))
	defer srv.Close()

	tests := []struct {
		name              string
		goos              string
		goarch            string
		home              string
		initialPaths      map[string]string
		fsFiles           map[string]fakeFileInfo
		xcodeSelectStdout string
		xcodeSelectErr    bool
		noGitShim         bool
		wantMisePath      string
		wantGitPath       string
		wantMiseInstalled bool
		wantGitInstalled  bool
		forbidInvoking    []string
		wantNoInstalls    bool
		wantNoXcodeSelect bool
	}{
		{
			name: "linux reuses existing functional mise and git",
			goos: "linux",
			home: "/home/alice",
			initialPaths: map[string]string{
				"mise": "/usr/local/bin/mise",
				"git":  "/usr/bin/git",
			},
			wantMisePath:      "/usr/local/bin/mise",
			wantGitPath:       "/usr/bin/git",
			wantMiseInstalled: false,
			wantGitInstalled:  false,
			wantNoInstalls:    true,
			wantNoXcodeSelect: true,
		},
		{
			name: "darwin reuses non-system git without invoking xcode-select",
			goos: "darwin",
			home: "/Users/alice",
			initialPaths: map[string]string{
				"mise": "/Users/alice/.local/bin/mise",
				"git":  "/opt/homebrew/bin/git",
			},
			wantMisePath:      "/Users/alice/.local/bin/mise",
			wantGitPath:       "/opt/homebrew/bin/git",
			wantMiseInstalled: false,
			wantGitInstalled:  false,
			wantNoInstalls:    true,
			wantNoXcodeSelect: true,
		},
		{
			name:   "darwin with /usr/bin/git stub and failing xcode-select never invokes /usr/bin/git and installs git-dist",
			goos:   "darwin",
			goarch: "arm64",
			home:   "/Users/alice",
			initialPaths: map[string]string{
				"mise": "/Users/alice/.local/bin/mise",
				"git":  "/usr/bin/git",
			},
			xcodeSelectErr:    true,
			wantMisePath:      "/Users/alice/.local/bin/mise",
			wantGitPath:       "/Users/alice/.local/share/mise/installs/git-dist/bin/git",
			wantMiseInstalled: false,
			wantGitInstalled:  true,
			forbidInvoking:    []string{"/usr/bin/git"},
		},
		{
			name: "darwin with /usr/bin/git stub where xcode-select succeeds but CLT git binary is missing never invokes /usr/bin/git",
			goos: "darwin",
			home: "/Users/alice",
			initialPaths: map[string]string{
				"mise": "/Users/alice/.local/bin/mise",
				"git":  "/usr/bin/git",
			},
			xcodeSelectStdout: "/Library/Developer/CommandLineTools\n",
			fsFiles:           map[string]fakeFileInfo{},
			noGitShim:         true,
			wantMisePath:      "/Users/alice/.local/bin/mise",
			wantGitPath:       "/Users/alice/.local/share/mise/installs/git-dist/bin/git",
			wantMiseInstalled: false,
			wantGitInstalled:  true,
			forbidInvoking:    []string{"/usr/bin/git"},
		},
		{
			name: "darwin with /usr/bin/git stub where CLT git binary is not executable never invokes /usr/bin/git",
			goos: "darwin",
			home: "/Users/alice",
			initialPaths: map[string]string{
				"mise": "/Users/alice/.local/bin/mise",
				"git":  "/usr/bin/git",
			},
			xcodeSelectStdout: "/Library/Developer/CommandLineTools\n",
			fsFiles: map[string]fakeFileInfo{
				"/Library/Developer/CommandLineTools/usr/bin/git": {name: "git", mode: 0o644},
			},
			wantMisePath:      "/Users/alice/.local/bin/mise",
			wantGitPath:       "/Users/alice/.local/share/mise/installs/git-dist/bin/git",
			wantMiseInstalled: false,
			wantGitInstalled:  true,
			forbidInvoking:    []string{"/usr/bin/git"},
		},
		{
			name: "darwin with real Xcode CLT reuses /usr/bin/git",
			goos: "darwin",
			home: "/Users/alice",
			initialPaths: map[string]string{
				"mise": "/Users/alice/.local/bin/mise",
				"git":  "/usr/bin/git",
			},
			xcodeSelectStdout: "/Library/Developer/CommandLineTools\n",
			fsFiles: map[string]fakeFileInfo{
				"/Library/Developer/CommandLineTools/usr/bin/git": {name: "git", mode: 0o755},
			},
			wantMisePath:      "/Users/alice/.local/bin/mise",
			wantGitPath:       "/usr/bin/git",
			wantMiseInstalled: false,
			wantGitInstalled:  false,
			wantNoInstalls:    true,
		},
		{
			name:              "clean linux missing both mise and git installs mise from installer URL then git-dist",
			goos:              "linux",
			home:              "/home/clean",
			initialPaths:      map[string]string{},
			wantMisePath:      "/home/clean/.local/bin/mise",
			wantGitPath:       "/home/clean/.local/share/mise/installs/git-dist/bin/git",
			wantMiseInstalled: true,
			wantGitInstalled:  true,
			wantNoXcodeSelect: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			arch := tc.goarch
			if arch == "" {
				arch = "amd64"
			}
			installedMisePath := filepath.Join(tc.home, ".local", "bin", "mise")
			installedGitShim := filepath.Join(tc.home, ".local", "share", "mise", "shims", "git")
			installedGitDirect := filepath.Join(tc.home, ".local", "share", "mise", "installs", "git-dist", "bin", "git")

			var runner *fakeRunner
			runner = newFakeRunner(tc.initialPaths, func(call recordedCall) (execx.Result, error) {
				switch {
				case call.Name == "xcode-select" && slices.Equal(call.Args, []string{"-p"}):
					if tc.xcodeSelectErr {
						return execx.Result{Stderr: "xcode-select: error: unable to get active developer directory\n", ExitCode: 2}, errors.New("exit status 2")
					}
					return execx.Result{Stdout: tc.xcodeSelectStdout}, nil

				case call.Name == "sh":
					if call.Stdin != testInstallerScript {
						return execx.Result{Stderr: "unexpected installer script", ExitCode: 1}, errors.New("unexpected script")
					}
					gotInstallPath, _ := execx.EnvValue(call.Env, "MISE_INSTALL_PATH")
					if gotInstallPath != installedMisePath {
						return execx.Result{Stderr: "wrong MISE_INSTALL_PATH: " + gotInstallPath, ExitCode: 1}, errors.New("wrong install path")
					}
					runner.SetPath("mise", installedMisePath)
					return execx.Result{Stdout: "installed mise\n"}, nil

				case strings.HasSuffix(call.Name, "/mise") && slices.Equal(call.Args, []string{"--version"}):
					return execx.Result{Stdout: "2026.1.0 linux-x64\n"}, nil

				case strings.HasSuffix(call.Name, "/mise") && slices.Equal(call.Args, []string{"use", "-g", GitDistBackend}):
					if !tc.noGitShim {
						runner.SetPath("git", installedGitShim)
					}
					return execx.Result{Stdout: "installed git-dist\n"}, nil

				case call.Name == installedGitShim:
					t.Errorf("Git shim invoked with %v", call.Args)
					return execx.Result{ExitCode: 1}, errors.New("untrusted workspace")

				case strings.HasSuffix(call.Name, "/mise") && slices.Equal(call.Args, []string{"which", "git"}):
					return execx.Result{Stdout: installedGitDirect + "\n"}, nil

				case strings.HasSuffix(call.Name, "/git") && slices.Equal(call.Args, []string{"--version"}):
					return execx.Result{Stdout: "git version 2.48.0\n"}, nil

				default:
					return execx.Result{Stderr: fmt.Sprintf("unexpected command: %s %v", call.Name, call.Args), ExitCode: 1}, errors.New("unexpected command")
				}
			})

			var verboseBuf bytes.Buffer
			printer := output.New(output.Options{
				Stdout:  io.Discard,
				Stderr:  &verboseBuf,
				Verbose: true,
			})

			b := New(Options{
				Runner:  runner,
				Printer: printer,
				GOOS:    tc.goos,
				GOARCH:  arch,
				HomeDir: tc.home,
				Env: []string{
					"HOME=" + tc.home,
					"PATH=/usr/bin:/bin",
					EnvMiseInstallURL + "=" + srv.URL,
				},
				HTTPClient: srv.Client(),
				Stat:       fakeStatMap(tc.fsFiles),
				MkdirAll:   func(string, os.FileMode) error { return nil },
			})

			got, err := b.EnsureBaseTools(context.Background())
			if err != nil {
				t.Fatalf("EnsureBaseTools() unexpected error: %v", err)
			}

			if got.MisePath != tc.wantMisePath {
				t.Errorf("MisePath = %q, want %q", got.MisePath, tc.wantMisePath)
			}
			if got.GitPath != tc.wantGitPath {
				t.Errorf("GitPath = %q, want %q", got.GitPath, tc.wantGitPath)
			}
			if got.MiseInstalled != tc.wantMiseInstalled {
				t.Errorf("MiseInstalled = %v, want %v", got.MiseInstalled, tc.wantMiseInstalled)
			}
			if got.GitInstalled != tc.wantGitInstalled {
				t.Errorf("GitInstalled = %v, want %v", got.GitInstalled, tc.wantGitInstalled)
			}

			wantPrefix := filepath.Join(tc.home, ".local", "bin") + string(os.PathListSeparator) +
				filepath.Join(tc.home, ".local", "share", "mise", "shims")
			if !strings.HasPrefix(got.EffectivePath, wantPrefix) {
				t.Errorf("EffectivePath = %q, want prefix %q", got.EffectivePath, wantPrefix)
			}

			for _, call := range runner.Calls() {
				for _, forbidden := range tc.forbidInvoking {
					if call.Name == forbidden {
						t.Errorf("forbidden command %q was invoked with args %v", call.Name, call.Args)
					}
				}
				if tc.wantNoInstalls {
					if call.Name == "sh" || (len(call.Args) > 0 && call.Args[0] == "use") {
						t.Errorf("unexpected install call when tools already exist: %s %v", call.Name, call.Args)
					}
				}
				if tc.wantNoXcodeSelect && call.Name == "xcode-select" {
					t.Errorf("unexpected xcode-select invocation on %s", tc.goos)
				}
				// Every subprocess call must receive effective PATH.
				if p, ok := execx.EnvValue(call.Env, "PATH"); !ok || p != b.EffectivePath() {
					t.Errorf("call %s %v missing effective PATH: got %q, want %q", call.Name, call.Args, p, b.EffectivePath())
				}
			}
		})
	}
}

func TestEnsureBaseToolsLinuxARM64(t *testing.T) {
	home := "/home/fixture"
	shims := filepath.Join(home, ".local", "share", "mise", "shims")
	gitShim := filepath.Join(shims, "git")
	const (
		misePath  = "/usr/local/bin/mise"
		distroGit = "/usr/bin/git"
		miseGit   = "/home/fixture/.local/share/mise/installs/git/bin/git"
	)
	for _, tc := range []struct {
		name          string
		firstGit      string
		resolvedGit   string
		distroPresent bool
		broken        bool
		wantGit       string
	}{
		{name: "missing"},
		{name: "broken", firstGit: distroGit, distroPresent: true, broken: true},
		{name: "distro Git", firstGit: distroGit, distroPresent: true, wantGit: distroGit},
		{name: "working mise Git", firstGit: gitShim, resolvedGit: miseGit, distroPresent: true, wantGit: miseGit},
		{name: "unresolved shim only", firstGit: gitShim},
		{name: "distro Git behind unresolved shim", firstGit: gitShim, distroPresent: true, wantGit: distroGit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := newFakeRunner(nil, func(call recordedCall) (execx.Result, error) {
				switch {
				case call.Name == misePath && slices.Equal(call.Args, []string{"--version"}):
					return execx.Result{}, nil
				case call.Name == misePath && slices.Equal(call.Args, []string{"which", "git"}):
					if call.Dir != home {
						t.Errorf("mise which git directory = %q, want %q", call.Dir, home)
					}
					if tc.resolvedGit != "" {
						return execx.Result{Stdout: tc.resolvedGit + "\n"}, nil
					}
					return execx.Result{ExitCode: 1}, errors.New("git is not configured")
				case (call.Name == distroGit || call.Name == miseGit) && slices.Equal(call.Args, []string{"--version"}):
					if tc.broken {
						return execx.Result{ExitCode: 1}, errors.New("git failed")
					}
					return execx.Result{}, nil
				default:
					t.Fatalf("unexpected command: %s %v", call.Name, call.Args)
					return execx.Result{}, nil
				}
			})
			b := New(Options{
				Runner: runner,
				GOOS:   "linux",
				GOARCH: "arm64",
				Env:    []string{"HOME=" + home, "PATH=/usr/bin"},
				LookPath: func(file, path string) (string, error) {
					switch file {
					case "mise":
						return misePath, nil
					case "git":
						if slices.Contains(filepath.SplitList(path), shims) && tc.firstGit != "" {
							return tc.firstGit, nil
						}
						if tc.distroPresent {
							return distroGit, nil
						}
					}
					return "", exec.ErrNotFound
				},
			})
			tools, err := b.EnsureBaseTools(t.Context())
			if tc.wantGit == "" {
				if !errors.Is(err, ErrDistroGitRequired) {
					t.Fatalf("EnsureBaseTools() = %+v, %v; want distro Git error", tools, err)
				}
				return
			}
			if err != nil || tools.GitPath != tc.wantGit || tools.GitInstalled {
				t.Fatalf("EnsureBaseTools() = %+v, %v; want to reuse %q", tools, err, tc.wantGit)
			}
			if got := b.ExistingTools(t.Context()).GitPath; got != tc.wantGit {
				t.Fatalf("ExistingTools().GitPath = %q, want %q", got, tc.wantGit)
			}
		})
	}
}

func TestEnsureBaseToolsCleanLinuxRealInstallerScript(t *testing.T) {
	tmpHome := t.TempDir()
	binDir := t.TempDir()

	// Symlink only core POSIX utilities into restricted PATH so neither host `mise` nor host `git` is visible.
	for _, cmd := range []string{"sh", "chmod", "mkdir", "dirname", "cat"} {
		target, err := exec.LookPath(cmd)
		if err != nil {
			t.Skipf("system tool %q not found: %v", cmd, err)
		}
		if err := os.Symlink(target, filepath.Join(binDir, cmd)); err != nil {
			t.Fatalf("symlink %s: %v", cmd, err)
		}
	}

	// Local httptest.Server serves a fake mise installer script that writes a fake `mise`
	// binary to $MISE_INSTALL_PATH. That fake `mise` handles `--version` and
	// `use -g github:Anchorpoint-Software/git-dist` by writing a fake `git` shim.
	installerScript := `#!/bin/sh
set -eu
mkdir -p "$(dirname "$MISE_INSTALL_PATH")"
cat > "$MISE_INSTALL_PATH" <<'EOF'
#!/bin/sh
set -eu
if [ "${1:-}" = "--version" ]; then
  echo "2026.3.0 linux-x64 (fake)"
  exit 0
fi
git_bin="${HOME}/.local/share/mise/installs/git-dist/bin/git"
if [ "${1:-}" = "use" ] && [ "${2:-}" = "-g" ] && [ "${3:-}" = "github:Anchorpoint-Software/git-dist" ]; then
  shim_dir="${HOME}/.local/share/mise/shims"
  mkdir -p "$shim_dir" "$(dirname "$git_bin")"
  printf '#!/bin/sh\nexit 1\n' > "${shim_dir}/git"
  cat > "$git_bin" <<'GITEOF'
#!/bin/sh
if [ "${1:-}" = "--version" ]; then
  echo "git version 2.49.0 (portable)"
  exit 0
fi
exit 0
GITEOF
  chmod +x "${shim_dir}/git" "$git_bin"
  exit 0
fi
if [ "${1:-}" = "which" ] && [ "${2:-}" = "git" ] && [ -x "$git_bin" ]; then
  printf '%s\n' "$git_bin"
  exit 0
fi
echo "unexpected mise args: $*" >&2
exit 1
EOF
chmod +x "$MISE_INSTALL_PATH"
`

	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, installerScript)
	}))
	defer srv.Close()

	env := []string{
		"HOME=" + tmpHome,
		"PATH=" + binDir,
		EnvMiseInstallURL + "=" + srv.URL,
	}

	b := New(Options{
		Runner:     execx.NewOSRunner(env),
		GOOS:       "linux",
		GOARCH:     "amd64",
		Env:        env,
		HTTPClient: srv.Client(),
	})

	// First run installs both mise (via HTTP script) and portable git (via mise).
	got, err := b.EnsureBaseTools(context.Background())
	if err != nil {
		t.Fatalf("first EnsureBaseTools() error: %v", err)
	}
	wantMise := filepath.Join(tmpHome, ".local", "bin", "mise")
	wantGit := filepath.Join(tmpHome, ".local", "share", "mise", "installs", "git-dist", "bin", "git")
	if got.MisePath != wantMise || !got.MiseInstalled {
		t.Errorf("first run mise = (%q, installed=%v), want (%q, true)", got.MisePath, got.MiseInstalled, wantMise)
	}
	if got.GitPath != wantGit || !got.GitInstalled {
		t.Errorf("first run git = (%q, installed=%v), want (%q, true)", got.GitPath, got.GitInstalled, wantGit)
	}
	if requests != 1 {
		t.Errorf("installer HTTP requests = %d, want 1", requests)
	}

	// Second run must be idempotent: reuse both binaries with zero extra HTTP downloads.
	got2, err := b.EnsureBaseTools(context.Background())
	if err != nil {
		t.Fatalf("second EnsureBaseTools() error: %v", err)
	}
	if got2.MiseInstalled || got2.GitInstalled {
		t.Errorf("second run should reuse tools: %+v", got2)
	}
	if requests != 1 {
		t.Errorf("installer HTTP requests after repeat run = %d, want 1", requests)
	}
}

func TestValidateInstallerURL(t *testing.T) {
	tests := []struct {
		rawURL  string
		wantErr bool
	}{
		{rawURL: "https://mise.run", wantErr: false},
		{rawURL: "https://example.com/install.sh", wantErr: false},
		{rawURL: "http://127.0.0.1:43210", wantErr: false},
		{rawURL: "http://localhost:8080/mise.run", wantErr: false},
		{rawURL: "http://[::1]:8080/mise.run", wantErr: false},
		{rawURL: "http://mise.run", wantErr: true},
		{rawURL: "file:///tmp/install.sh", wantErr: true},
		{rawURL: "://bad", wantErr: true},
		{rawURL: "https://", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.rawURL, func(t *testing.T) {
			err := validateInstallerURL(tc.rawURL)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateInstallerURL(%q) err = %v, wantErr %v", tc.rawURL, err, tc.wantErr)
			}
		})
	}
}

func TestNormalizeOrigin(t *testing.T) {
	tests := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{raw: "https://r2ware.dev", want: "https://r2ware.dev"},
		{raw: "HTTPS://R2Ware.Dev/", want: "https://r2ware.dev"},
		{raw: "https://r2ware.dev/git/expfly.git", want: "https://r2ware.dev"},
		{raw: "https://r2ware.dev:443/git/expfly.git?x=1#top", want: "https://r2ware.dev"},
		{raw: "http://r2ware.dev:80/foo", want: "http://r2ware.dev"},
		{raw: "https://r2ware.dev:8443/git/expfly.git", want: "https://r2ware.dev:8443"},
		{raw: "http://127.0.0.1:3000/repo", want: "http://127.0.0.1:3000"},
		{raw: "https://user:pass@r2ware.dev/repo", want: "https://r2ware.dev"},
		{raw: "https://[::1]:8443/repo", want: "https://[::1]:8443"},
		{raw: "https://[::1]/repo", want: "https://[::1]"},
		{raw: "", wantErr: true},
		{raw: "r2ware.dev", wantErr: true},
		{raw: "ssh://git@r2ware.dev/expfly.git", wantErr: true},
		{raw: "https://", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := NormalizeOrigin(tc.raw)
			if (err != nil) != tc.wantErr {
				t.Fatalf("NormalizeOrigin(%q) err = %v, wantErr %v", tc.raw, err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("NormalizeOrigin(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestEnsureR2wareAuthHelperTable(t *testing.T) {
	tests := []struct {
		name                string
		origin              string
		wantOrigin          string
		helperPresent       bool
		initialConfigLines  []string // nil means unset (git config --get-all exits 1)
		wantHelperInstalled bool
		wantConfigUpdated   bool
		wantAddCalls        int
		wantUnsetCalls      int
	}{
		{
			name:                "installs missing helper and writes initial config",
			origin:              "https://r2ware.dev",
			wantOrigin:          "https://r2ware.dev",
			helperPresent:       false,
			initialConfigLines:  nil,
			wantHelperInstalled: true,
			wantConfigUpdated:   true,
			wantAddCalls:        2,
			wantUnsetCalls:      1,
		},
		{
			name:                "already configured helper is a no-op with zero git config writes",
			origin:              "https://r2ware.dev",
			wantOrigin:          "https://r2ware.dev",
			helperPresent:       true,
			initialConfigLines:  []string{"", "r2ware"},
			wantHelperInstalled: false,
			wantConfigUpdated:   false,
			wantAddCalls:        0,
			wantUnsetCalls:      0,
		},
		{
			name:                "normalizes partial config missing empty reset entry",
			origin:              "HTTPS://R2Ware.Dev:443/git/site.git",
			wantOrigin:          "https://r2ware.dev",
			helperPresent:       true,
			initialConfigLines:  []string{"r2ware"},
			wantHelperInstalled: false,
			wantConfigUpdated:   true,
			wantAddCalls:        2,
			wantUnsetCalls:      1,
		},
		{
			name:                "normalizes empty-only entry",
			origin:              "https://r2ware.dev",
			wantOrigin:          "https://r2ware.dev",
			helperPresent:       true,
			initialConfigLines:  []string{""},
			wantHelperInstalled: false,
			wantConfigUpdated:   true,
			wantAddCalls:        2,
			wantUnsetCalls:      1,
		},
		{
			name:                "normalizes duplicate r2ware entries",
			origin:              "https://r2ware.dev",
			wantOrigin:          "https://r2ware.dev",
			helperPresent:       true,
			initialConfigLines:  []string{"", "r2ware", "r2ware"},
			wantHelperInstalled: false,
			wantConfigUpdated:   true,
			wantAddCalls:        2,
			wantUnsetCalls:      1,
		},
		{
			name:                "normalizes corrupt helper entry with osxkeychain",
			origin:              "https://r2ware.dev:8443/repo",
			wantOrigin:          "https://r2ware.dev:8443",
			helperPresent:       true,
			initialConfigLines:  []string{"", "osxkeychain", "r2ware"},
			wantHelperInstalled: false,
			wantConfigUpdated:   true,
			wantAddCalls:        2,
			wantUnsetCalls:      1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			home := "/home/alice"
			misePath := "/home/alice/.local/bin/mise"
			gitPath := "/usr/bin/git"
			helperPath := "/home/alice/.local/share/mise/shims/git-credential-r2ware"

			paths := map[string]string{
				"mise": misePath,
				"git":  gitPath,
			}
			if tc.helperPresent {
				paths[credentialHelperBinary] = helperPath
			}

			configStore := make(map[string][]string)
			wantKey := "credential." + tc.wantOrigin + ".helper"
			if tc.initialConfigLines != nil {
				configStore[wantKey] = slices.Clone(tc.initialConfigLines)
			}
			// Pre-populate an unrelated host to verify it is never modified.
			otherKey := "credential.https://github.com.helper"
			configStore[otherKey] = []string{"osxkeychain"}

			var runner *fakeRunner
			runner = newFakeRunner(paths, func(call recordedCall) (execx.Result, error) {
				switch {
				case call.Name == misePath && slices.Equal(call.Args, []string{"use", "-g", CredentialHelperBackend}):
					runner.SetPath(credentialHelperBinary, helperPath)
					return execx.Result{Stdout: "installed git-credential-r2ware\n"}, nil

				case call.Name == gitPath && len(call.Args) >= 4 && call.Args[0] == "config" && call.Args[1] == "--global":
					op := call.Args[2]
					key := call.Args[3]
					switch op {
					case "--get-all":
						vals, ok := configStore[key]
						if !ok || len(vals) == 0 {
							return execx.Result{ExitCode: 1}, errors.New("exit status 1")
						}
						return execx.Result{Stdout: strings.Join(vals, "\n") + "\n"}, nil
					case "--unset-all":
						if _, ok := configStore[key]; !ok {
							return execx.Result{ExitCode: 5}, errors.New("exit status 5")
						}
						delete(configStore, key)
						return execx.Result{}, nil
					case "--add":
						if len(call.Args) != 5 {
							return execx.Result{ExitCode: 1}, errors.New("missing value")
						}
						configStore[key] = append(configStore[key], call.Args[4])
						return execx.Result{}, nil
					}
				}
				return execx.Result{Stderr: fmt.Sprintf("unexpected command: %s %v", call.Name, call.Args), ExitCode: 1}, errors.New("unexpected command")
			})

			b := New(Options{
				Runner:  runner,
				GOOS:    "linux",
				HomeDir: home,
				Env:     []string{"HOME=" + home, "PATH=/usr/bin:/bin"},
			})

			// First run.
			got, err := b.EnsureR2wareAuthHelper(context.Background(), tc.origin)
			if err != nil {
				t.Fatalf("first EnsureR2wareAuthHelper() error: %v", err)
			}
			if got.Origin != tc.wantOrigin {
				t.Errorf("Origin = %q, want %q", got.Origin, tc.wantOrigin)
			}
			if got.HelperPath != helperPath {
				t.Errorf("HelperPath = %q, want %q", got.HelperPath, helperPath)
			}
			if got.HelperInstalled != tc.wantHelperInstalled {
				t.Errorf("HelperInstalled = %v, want %v", got.HelperInstalled, tc.wantHelperInstalled)
			}
			if got.ConfigUpdated != tc.wantConfigUpdated {
				t.Errorf("ConfigUpdated = %v, want %v", got.ConfigUpdated, tc.wantConfigUpdated)
			}

			var addCalls, unsetCalls int
			for _, c := range runner.Calls() {
				if c.Name == gitPath && len(c.Args) >= 3 && c.Args[0] == "config" {
					switch c.Args[2] {
					case "--add":
						addCalls++
					case "--unset-all":
						unsetCalls++
					}
				}
			}
			if addCalls != tc.wantAddCalls {
				t.Errorf("first run --add calls = %d, want %d", addCalls, tc.wantAddCalls)
			}
			if unsetCalls != tc.wantUnsetCalls {
				t.Errorf("first run --unset-all calls = %d, want %d", unsetCalls, tc.wantUnsetCalls)
			}

			if !slices.Equal(configStore[wantKey], []string{"", "r2ware"}) {
				t.Errorf("config[%s] = %#v, want [\"\", \"r2ware\"]", wantKey, configStore[wantKey])
			}
			if !slices.Equal(configStore[otherKey], []string{"osxkeychain"}) {
				t.Errorf("unrelated host config modified: %#v", configStore[otherKey])
			}

			// Second run MUST be completely idempotent: zero --add and zero --unset-all calls.
			callsBeforeSecond := len(runner.Calls())
			got2, err := b.EnsureR2wareAuthHelper(context.Background(), tc.origin)
			if err != nil {
				t.Fatalf("second EnsureR2wareAuthHelper() error: %v", err)
			}
			if got2.HelperInstalled || got2.ConfigUpdated {
				t.Errorf("second run should be a no-op: %+v", got2)
			}
			for _, c := range runner.Calls()[callsBeforeSecond:] {
				if c.Name == gitPath && len(c.Args) >= 3 && (c.Args[2] == "--add" || c.Args[2] == "--unset-all") {
					t.Errorf("second run issued unexpected mutating git config call: %v", c.Args)
				}
				if c.Name == misePath {
					t.Errorf("second run issued unexpected mise call: %v", c.Args)
				}
			}
		})
	}
}

func TestEnsureR2wareAuthHelperRealGitConfigIdempotency(t *testing.T) {
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed on test host")
	}

	tmpDir := t.TempDir()
	globalConfig := filepath.Join(tmpDir, "gitconfig")
	localBin := filepath.Join(tmpDir, ".local", "bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatalf("mkdir local bin: %v", err)
	}
	// Place a dummy executable git-credential-r2ware in ~/.local/bin.
	helperBin := filepath.Join(localBin, credentialHelperBinary)
	if err := os.WriteFile(helperBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake helper: %v", err)
	}

	// Seed an unrelated host and a corrupt r2ware.dev entry.
	initialGitConfig := `[credential]
	helper = store
[credential "https://github.com"]
	helper = osxkeychain
[credential "https://r2ware.dev"]
	helper = r2ware
	helper = osxkeychain
`
	if err := os.WriteFile(globalConfig, []byte(initialGitConfig), 0o600); err != nil {
		t.Fatalf("write gitconfig: %v", err)
	}

	env := []string{
		"HOME=" + tmpDir,
		"PATH=" + filepath.Dir(gitBin),
		"GIT_CONFIG_GLOBAL=" + globalConfig,
		"GIT_CONFIG_NOSYSTEM=1",
	}
	b := New(Options{
		Runner: execx.NewOSRunner(env),
		GOOS:   "linux",
		Env:    env,
	})

	res1, err := b.EnsureR2wareAuthHelper(context.Background(), "https://r2ware.dev/git/expfly.git")
	if err != nil {
		t.Fatalf("first EnsureR2wareAuthHelper() error: %v", err)
	}
	if !res1.ConfigUpdated {
		t.Fatalf("expected first run to repair corrupt config")
	}

	// Verify second run sees exact ["", "r2ware"] and makes no changes.
	res2, err := b.EnsureR2wareAuthHelper(context.Background(), "https://r2ware.dev")
	if err != nil {
		t.Fatalf("second EnsureR2wareAuthHelper() error: %v", err)
	}
	if res2.ConfigUpdated {
		t.Fatalf("expected second run to be idempotent (ConfigUpdated=false)")
	}

	// Verify real git config values for r2ware.dev, github.com, and global credential.helper.
	checkConfig := func(key string, want []string) {
		t.Helper()
		cmd := exec.Command(gitBin, "config", "--global", "--get-all", key)
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git config --get-all %s failed: %v", key, err)
		}
		got := parseGitConfigLines(string(out))
		if !slices.Equal(got, want) {
			t.Errorf("git config %s = %#v, want %#v", key, got, want)
		}
	}

	checkConfig("credential.https://r2ware.dev.helper", []string{"", "r2ware"})
	checkConfig("credential.https://github.com.helper", []string{"osxkeychain"})
	checkConfig("credential.helper", []string{"store"})
}

func TestFormatCmdErrorRedactsSecrets(t *testing.T) {
	err := formatCmdError(
		"install mise",
		execx.Result{Stderr: "Authorization: Bearer r2g_supersecrettoken12345 failed\n"},
		errors.New("exit status 1"),
	)
	if strings.Contains(err.Error(), "r2g_supersecrettoken12345") {
		t.Fatalf("secret leaked in error: %v", err)
	}
}

func TestEnsureBaseToolsMiseDownloadError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	runner := newFakeRunner(map[string]string{}, nil)
	b := New(Options{
		Runner:     runner,
		GOOS:       "linux",
		HomeDir:    "/home/alice",
		Env:        []string{"HOME=/home/alice", "PATH=/usr/bin", EnvMiseInstallURL + "=" + srv.URL},
		HTTPClient: srv.Client(),
		MkdirAll:   func(string, os.FileMode) error { return nil },
	})

	if _, err := b.EnsureBaseTools(context.Background()); err == nil {
		t.Fatalf("expected error on HTTP 503 installer download, got nil")
	}
	if len(runner.Calls()) != 0 {
		t.Fatalf("expected zero subprocess calls on HTTP error, got %d", len(runner.Calls()))
	}
}

func TestEnsureR2wareAuthHelperGuardsDarwinGitStub(t *testing.T) {
	runner := newFakeRunner(map[string]string{
		"git-credential-r2ware": "/Users/alice/.local/share/mise/shims/git-credential-r2ware",
		"git":                   "/usr/bin/git",
	}, func(call recordedCall) (execx.Result, error) {
		if call.Name == "xcode-select" && slices.Equal(call.Args, []string{"-p"}) {
			return execx.Result{ExitCode: 2}, errors.New("exit status 2")
		}
		return execx.Result{ExitCode: 1}, fmt.Errorf("unexpected call: %s %v", call.Name, call.Args)
	})

	b := New(Options{
		Runner:  runner,
		GOOS:    "darwin",
		HomeDir: "/Users/alice",
		Env:     []string{"HOME=/Users/alice", "PATH=/usr/bin"},
	})

	if _, err := b.EnsureR2wareAuthHelper(context.Background(), "https://r2ware.dev"); err == nil {
		t.Fatalf("expected error when only darwin /usr/bin/git stub is present")
	}
	for _, c := range runner.Calls() {
		if c.Name == "/usr/bin/git" {
			t.Fatalf("/usr/bin/git stub was invoked: %v", c.Args)
		}
	}
}

func TestGlobalMiseInstallsUseHomeDirAndDisableMinReleaseAgeForHelper(t *testing.T) {
	home := "/home/alice"
	misePath := "/home/alice/.local/bin/mise"
	gitPath := "/home/alice/.local/share/mise/installs/git-dist/bin/git"
	gitShim := "/home/alice/.local/share/mise/shims/git"
	helperPath := "/home/alice/.local/share/mise/shims/git-credential-r2ware"

	var gitInstallDir string
	var helperInstallDir string
	var helperInstallMinAge string
	var miseWhichDirs []string

	var runner *fakeRunner
	runner = newFakeRunner(map[string]string{
		"mise": misePath,
	}, func(call recordedCall) (execx.Result, error) {
		switch {
		case call.Name == misePath && slices.Equal(call.Args, []string{"--version"}):
			return execx.Result{Stdout: "2026.12.6\n"}, nil
		case call.Name == misePath && slices.Equal(call.Args, []string{"use", "-g", GitDistBackend}):
			gitInstallDir = call.Dir
			return execx.Result{Stdout: "installed\n"}, nil
		case call.Name == misePath && slices.Equal(call.Args, []string{"which", "git"}):
			miseWhichDirs = append(miseWhichDirs, call.Dir)
			runner.SetPath("git", gitShim)
			return execx.Result{Stdout: gitPath + "\n"}, nil
		case call.Name == gitPath && slices.Equal(call.Args, []string{"--version"}):
			return execx.Result{Stdout: "git version 2.54.0\n"}, nil
		case call.Name == misePath && slices.Equal(call.Args, []string{"use", "-g", CredentialHelperBackend}):
			helperInstallDir = call.Dir
			helperInstallMinAge, _ = execx.EnvValue(call.Env, "MISE_MINIMUM_RELEASE_AGE")
			return execx.Result{Stdout: "installed\n"}, nil
		case call.Name == misePath && slices.Equal(call.Args, []string{"which", credentialHelperBinary}):
			miseWhichDirs = append(miseWhichDirs, call.Dir)
			runner.SetPath(credentialHelperBinary, helperPath)
			return execx.Result{Stdout: helperPath + "\n"}, nil
		case call.Name == gitPath && slices.Equal(call.Args, []string{"config", "--global", "--get-all", "credential.https://r2ware.dev.helper"}):
			return execx.Result{Stdout: "\nr2ware\n"}, nil
		default:
			return execx.Result{ExitCode: 1}, fmt.Errorf("unexpected call: %s %v", call.Name, call.Args)
		}
	})

	b := New(Options{
		Runner:  runner,
		GOOS:    "linux",
		GOARCH:  "amd64",
		HomeDir: home,
		Env:     []string{"HOME=" + home, "PATH=/usr/bin"},
	})

	if _, err := b.EnsureBaseTools(context.Background()); err != nil {
		t.Fatalf("EnsureBaseTools error: %v", err)
	}
	if _, err := b.EnsureR2wareAuthHelper(context.Background(), "https://r2ware.dev"); err != nil {
		t.Fatalf("EnsureR2wareAuthHelper error: %v", err)
	}

	if gitInstallDir != home {
		t.Errorf("git-dist mise use Dir = %q, want %q", gitInstallDir, home)
	}
	if helperInstallDir != home {
		t.Errorf("credential helper mise use Dir = %q, want %q", helperInstallDir, home)
	}
	if helperInstallMinAge != "0" {
		t.Errorf("credential helper MISE_MINIMUM_RELEASE_AGE = %q, want %q", helperInstallMinAge, "0")
	}
	if len(miseWhichDirs) != 3 {
		t.Fatalf("expected 3 mise which calls, got %d", len(miseWhichDirs))
	}
	for i, dir := range miseWhichDirs {
		if dir != home {
			t.Errorf("mise which call %d Dir = %q, want %q", i, dir, home)
		}
	}
}
