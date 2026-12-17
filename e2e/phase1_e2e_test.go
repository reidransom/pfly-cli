//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

var (
	pflyBinaryPath string
	repoRootDir    string
)

func TestMain(m *testing.M) {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e setup: getwd: %v\n", err)
		os.Exit(1)
	}
	repoRootDir = filepath.Dir(wd)

	tmpDir, err := os.MkdirTemp("", "pfly-e2e-bin-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e setup: mktemp: %v\n", err)
		os.Exit(1)
	}

	pflyBinaryPath = filepath.Join(tmpDir, "pfly")
	buildCmd := exec.Command("go", "build", "-o", pflyBinaryPath, "./cmd/pfly")
	buildCmd.Dir = repoRootDir
	if out, err := buildCmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "e2e setup: go build ./cmd/pfly failed: %v\n%s\n", err, string(out))
		_ = os.RemoveAll(tmpDir)
		os.Exit(1)
	}

	code := m.Run()
	_ = os.RemoveAll(tmpDir)
	os.Exit(code)
}

func runPfly(t *testing.T, env []string, cwd string, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, pflyBinaryPath, args...)
	cmd.Dir = cwd
	cmd.Env = env

	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf

	err := cmd.Run()
	if err == nil {
		return outBuf.String(), errBuf.String(), 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return outBuf.String(), errBuf.String(), exitErr.ExitCode()
	}
	t.Fatalf("failed to execute pfly %v: %v (stdout=%q stderr=%q)", args, err, outBuf.String(), errBuf.String())
	return "", "", -1
}

func requireHostTools(t *testing.T) (gitPath, misePath string) {
	t.Helper()
	var err error
	gitPath, err = exec.LookPath("git")
	if err != nil {
		t.Skip("host git not found on PATH")
	}
	misePath, err = exec.LookPath("mise")
	if err != nil {
		t.Skip("host mise not found on PATH")
	}
	return gitPath, misePath
}

// createMinimalPathBin builds a minimal PATH directory containing only basic POSIX
// shell utilities — explicitly excluding mise, git, git-credential-r2ware, node, and python.
func createMinimalPathBin(t *testing.T) string {
	t.Helper()
	binDir := filepath.Join(t.TempDir(), "minimal-bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir minimal-bin: %v", err)
	}

	requiredTools := []string{
		"sh", "bash", "chmod", "mkdir", "cat", "cp", "rm", "mv",
		"printf", "env", "dirname", "basename", "touch", "head",
		"grep", "sed", "ln", "sleep", "kill", "true", "false", "test", "[",
	}
	for _, name := range requiredTools {
		target, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		if err := os.Symlink(target, filepath.Join(binDir, name)); err != nil {
			t.Fatalf("symlink %s: %v", name, err)
		}
	}

	// Verify forbidden tools are absent from minimal-bin.
	for _, forbidden := range []string{"mise", "git", "git-credential-r2ware", "node", "python", "python3"} {
		if _, err := os.Stat(filepath.Join(binDir, forbidden)); err == nil {
			t.Fatalf("minimal-bin unexpectedly contains %s", forbidden)
		}
	}

	return binDir
}

func isolatedEnv(t *testing.T, homeDir, pathEnv string, extra ...string) []string {
	t.Helper()
	tmpDir := filepath.Join(homeDir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		t.Fatalf("mkdir tmpDir: %v", err)
	}

	env := []string{
		"HOME=" + homeDir,
		"PATH=" + pathEnv,
		"TMPDIR=" + tmpDir,
		"LANG=C.UTF-8",
		"XDG_CONFIG_HOME=" + filepath.Join(homeDir, ".config"),
		"XDG_DATA_HOME=" + filepath.Join(homeDir, ".local", "share"),
		"XDG_STATE_HOME=" + filepath.Join(homeDir, ".local", "state"),
		"XDG_CACHE_HOME=" + filepath.Join(homeDir, ".cache"),
		"MISE_DATA_DIR=" + filepath.Join(homeDir, ".local", "share", "mise"),
		"MISE_STATE_DIR=" + filepath.Join(homeDir, ".local", "state", "mise"),
		"MISE_CACHE_DIR=" + filepath.Join(homeDir, ".cache", "mise"),
		"MISE_CONFIG_DIR=" + filepath.Join(homeDir, ".config", "mise"),
		"MISE_GLOBAL_CONFIG_FILE=" + filepath.Join(homeDir, ".config", "mise", "config.toml"),
		"MISE_TRUSTED_CONFIG_PATHS=",
		"MISE_YES=1",
		"MISE_OFFLINE=true",
		"GIT_ALLOW_PROTOCOL=file",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + filepath.Join(homeDir, ".gitconfig"),
		"R2WARE_GIT_NO_BROWSER=",
	}
	env = append(env, extra...)
	return env
}

func runGitOrFail(t *testing.T, gitBin string, env []string, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(gitBin, args...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func readGitConfigAll(t *testing.T, gitBin string, env []string, key string) []string {
	t.Helper()
	cmd := exec.Command(gitBin, "config", "--global", "--get-all", key)
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return nil
		}
		t.Fatalf("git config --global --get-all %s failed: %v", key, err)
	}
	raw := strings.ReplaceAll(string(out), "\r\n", "\n")
	if raw == "" {
		return nil
	}
	raw = strings.TrimSuffix(raw, "\n")
	return strings.Split(raw, "\n")
}

func assertNoShellRCFiles(t *testing.T, homeDir string) {
	t.Helper()
	rcFiles := []string{
		".bashrc",
		".bash_profile",
		".zshrc",
		".zprofile",
		".zshenv",
		".profile",
		filepath.Join(".config", "fish", "config.fish"),
	}
	for _, rel := range rcFiles {
		full := filepath.Join(homeDir, rel)
		if _, err := os.Stat(full); err == nil {
			t.Errorf("bootstrap/CLI must not create or modify shell RC file %s", full)
		}
	}
}

// Only check controlled human output, never arbitrary subjects or provider notices.
var routineJargonRE = regexp.MustCompile(`(?i)\b(git|mise|clone|cloned|cloning|commit|committed|branch|branches|checkout|push|pushed|deploy|deployed|deployment|[a-f0-9]{40}|[a-f0-9]{64})\b|origin/|\[verbose\]`)

func assertNoRoutineJargon(t *testing.T, label, text string) {
	t.Helper()
	if matches := routineJargonRE.FindAllString(text, -1); len(matches) > 0 {
		t.Errorf("%s contains raw technical jargon %v (violates PRD §9):\n%s", label, matches, text)
	}
}

var (
	rawR2TokenRE     = regexp.MustCompile(`\br2[grda]_[A-Za-z0-9._-]+`)
	rawPasswordValRE = regexp.MustCompile(`(?i)\bpassword\s*=\s*["']?([^"'\s&\[\r\n]+)`)
	rawAuthBearerRE  = regexp.MustCompile(`(?i)authorization["']?\s*:\s*["']?bearer\s+([^\s"'\[\r\n]+)`)
)

func assertNoSecrets(t *testing.T, label, text string, forbiddenLiterals ...string) {
	t.Helper()
	for _, secret := range forbiddenLiterals {
		if secret != "" && strings.Contains(text, secret) {
			t.Errorf("%s leaked secret literal %q:\n%s", label, secret, text)
		}
	}
	if match := rawR2TokenRE.FindString(text); match != "" {
		t.Errorf("%s leaked r2ware token pattern %q:\n%s", label, match, text)
	}
	for _, m := range rawPasswordValRE.FindAllStringSubmatch(text, -1) {
		if len(m) > 1 && m[1] != "[REDACTED]" {
			t.Errorf("%s leaked password value %q:\n%s", label, m[0], text)
		}
	}
	for _, m := range rawAuthBearerRE.FindAllStringSubmatch(text, -1) {
		if len(m) > 1 && m[1] != "[REDACTED]" {
			t.Errorf("%s leaked Authorization Bearer token %q:\n%s", label, m[0], text)
		}
	}
}

func mockCredentialHelperScript(traceFile, whoamiName, whoamiEmail, whoamiScope, secretPassword string) string {
	return fmt.Sprintf(`#!/bin/sh
set -eu
echo "helper $*" >> %q
case "${1:-}" in
  get)
    cat >/dev/null
    printf 'protocol=https\nhost=r2ware.dev\nusername=git\npassword=%s\n\n'
    ;;
  whoami)
    printf '{"origin":"https://r2ware.dev","name":%q,"email":%q,"scope":%q}\n'
    ;;
  sign-out)
    exit 0
    ;;
  *)
    echo "unexpected helper subcommand: $*" >&2
    exit 1
    ;;
esac
`, traceFile, secretPassword, whoamiName, whoamiEmail, whoamiScope)
}

// startMockMiseInstallerServer serves an offline shell installer script over local HTTP
// (PFLY_MISE_INSTALL_URL) that installs a mock mise binary into $MISE_INSTALL_PATH.
// The mock mise implements --version, use -g for git-dist and git-credential-r2ware, and
// which, while delegating trust/install/tasks/run to the real host mise binary.
func startMockMiseInstallerServer(t *testing.T, realGit, realMise, traceFile, helperScript string) (*httptest.Server, *atomic.Int32) {
	t.Helper()

	helperSrc := filepath.Join(t.TempDir(), "git-credential-r2ware.sh")
	if err := os.WriteFile(helperSrc, []byte(helperScript), 0o755); err != nil {
		t.Fatalf("write helperSrc: %v", err)
	}

	mockMiseBody := fmt.Sprintf(`#!/bin/sh
set -eu
echo "mise $*" >> %q
SHIMS_DIR="${MISE_DATA_DIR:-${XDG_DATA_HOME:-$HOME/.local/share}/mise}/shims"
if [ "${1:-}" = "--version" ]; then
  echo "2026.12.0 linux-x64 (pfly-e2e-mock)"
  exit 0
fi
if [ "${1:-}" = "use" ] && [ "${2:-}" = "-g" ]; then
  mkdir -p "$SHIMS_DIR"
  case "${3:-}" in
    github:Anchorpoint-Software/git-dist)
      cat > "$SHIMS_DIR/git" <<'GITEOF'
#!/bin/sh
exec %s "$@"
GITEOF
      chmod 755 "$SHIMS_DIR/git"
      exit 0
      ;;
    github:reidransom/git-credential-r2ware)
      cp %q "$SHIMS_DIR/git-credential-r2ware"
      chmod 755 "$SHIMS_DIR/git-credential-r2ware"
      exit 0
      ;;
  esac
fi
if [ "${1:-}" = "which" ]; then
  if [ -x "$SHIMS_DIR/${2:-}" ]; then
    echo "$SHIMS_DIR/${2:-}"
    exit 0
  fi
  exit 1
fi
exec %s "$@"
`, traceFile, realGit, helperSrc, realMise)

	mockMiseSrc := filepath.Join(t.TempDir(), "mock-mise.sh")
	if err := os.WriteFile(mockMiseSrc, []byte(mockMiseBody), 0o755); err != nil {
		t.Fatalf("write mockMiseSrc: %v", err)
	}

	installerScript := fmt.Sprintf(`#!/bin/sh
set -eu
DEST="${MISE_INSTALL_PATH:-$HOME/.local/bin/mise}"
mkdir -p "$(dirname "$DEST")"
cp %q "$DEST"
chmod 755 "$DEST"
`, mockMiseSrc)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, installerScript)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func createBareWebsiteRepo(t *testing.T, gitBin string, env []string, slug, miseTOML string) string {
	t.Helper()
	root := t.TempDir()
	barePath := filepath.Join(root, slug+".git")
	seedDir := filepath.Join(root, "seed")
	if err := os.MkdirAll(seedDir, 0o755); err != nil {
		t.Fatalf("mkdir seed: %v", err)
	}

	gitEnv := append(slices.Clone(env),
		"GIT_AUTHOR_NAME=Fixture Seed",
		"GIT_AUTHOR_EMAIL=seed@example.com",
		"GIT_COMMITTER_NAME=Fixture Seed",
		"GIT_COMMITTER_EMAIL=seed@example.com",
	)
	runGitOrFail(t, gitBin, gitEnv, root, "init", "--bare", "--initial-branch=main", barePath)
	runGitOrFail(t, gitBin, gitEnv, seedDir, "init", "--initial-branch=main")

	if err := os.WriteFile(filepath.Join(seedDir, "index.md"), []byte("# Welcome to My Website\n"), 0o644); err != nil {
		t.Fatalf("write index.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(seedDir, "mise.toml"), []byte(miseTOML), 0o644); err != nil {
		t.Fatalf("write mise.toml: %v", err)
	}

	runGitOrFail(t, gitBin, gitEnv, seedDir, "add", ".")
	runGitOrFail(t, gitBin, gitEnv, seedDir, "commit", "-m", "initial website")
	runGitOrFail(t, gitBin, gitEnv, seedDir, "remote", "add", "origin", barePath)
	runGitOrFail(t, gitBin, gitEnv, seedDir, "push", "-u", "origin", "main")
	return barePath
}

func TestE2E_CleanEnvironmentBootstrap(t *testing.T) {
	realGit, realMise := requireHostTools(t)

	minimalBin := createMinimalPathBin(t)
	homeDir := t.TempDir()
	traceFile := filepath.Join(t.TempDir(), "bootstrap-trace.log")

	secretPassword := "r2g_clean_env_secret_token_987"
	helperScript := mockCredentialHelperScript(traceFile, "Ada Lovelace", "ada@example.com", "preview", secretPassword)
	installerSrv, installerHits := startMockMiseInstallerServer(t, realGit, realMise, traceFile, helperScript)

	env := isolatedEnv(t, homeDir, minimalBin,
		"PFLY_MISE_INSTALL_URL="+installerSrv.URL+"/install.sh",
	)

	// 1. First run on a completely clean HOME + minimal PATH (no mise, no git, no helper, no node/python).
	stdout, stderr, code := runPfly(t, env, homeDir, "login", "--origin", "https://r2ware.dev", "--headless")
	if code != 0 {
		t.Fatalf("pfly login (clean bootstrap) failed with exit %d:\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if stderr != "" {
		t.Errorf("expected empty stderr on default login success, got:\n%s", stderr)
	}

	// Verify automatic tool installation happened via mise + git-dist + git-credential-r2ware.
	if got := installerHits.Load(); got != 1 {
		t.Fatalf("expected mise installer HTTP endpoint called once, got %d", got)
	}
	miseBinPath := filepath.Join(homeDir, ".local", "bin", "mise")
	if info, err := os.Stat(miseBinPath); err != nil || info.Mode()&0o111 == 0 {
		t.Fatalf("expected executable mise at %s, err=%v", miseBinPath, err)
	}
	shimsDir := filepath.Join(homeDir, ".local", "share", "mise", "shims")
	for _, shim := range []string{"git", "git-credential-r2ware"} {
		shimPath := filepath.Join(shimsDir, shim)
		if info, err := os.Stat(shimPath); err != nil || info.Mode()&0o111 == 0 {
			t.Fatalf("expected executable shim at %s, err=%v", shimPath, err)
		}
	}

	traceBytes, err := os.ReadFile(traceFile)
	if err != nil {
		t.Fatalf("read traceFile: %v", err)
	}
	trace := string(traceBytes)
	for _, wantCall := range []string{
		"mise use -g github:Anchorpoint-Software/git-dist",
		"mise use -g github:reidransom/git-credential-r2ware",
		"helper get",
		"helper whoami --json https://r2ware.dev",
	} {
		if !strings.Contains(trace, wantCall) {
			t.Errorf("bootstrap trace missing %q:\n%s", wantCall, trace)
		}
	}

	// Verify host-scoped credential helper & Git authorship were written to isolated GIT_CONFIG_GLOBAL.
	helpers := readGitConfigAll(t, realGit, env, "credential.https://r2ware.dev.helper")
	if !slices.Equal(helpers, []string{"", "r2ware"}) {
		t.Errorf("credential.https://r2ware.dev.helper = %#v, want [\"\", \"r2ware\"]", helpers)
	}
	if gotName := runGitOrFail(t, realGit, env, homeDir, "config", "--global", "--get", "user.name"); gotName != "Ada Lovelace" {
		t.Errorf("git user.name = %q, want Ada Lovelace", gotName)
	}
	if gotEmail := runGitOrFail(t, realGit, env, homeDir, "config", "--global", "--get", "user.email"); gotEmail != "ada@example.com" {
		t.Errorf("git user.email = %q, want ada@example.com", gotEmail)
	}

	// Verify XDG auth.json permissions and non-secret content.
	authDir := filepath.Join(homeDir, ".local", "state", "pfly")
	authPath := filepath.Join(authDir, "auth.json")
	dirInfo, err := os.Stat(authDir)
	if err != nil {
		t.Fatalf("stat authDir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Errorf("auth dir mode = %o, want 0700", perm)
	}
	fileInfo, err := os.Stat(authPath)
	if err != nil {
		t.Fatalf("stat auth.json: %v", err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0o600 {
		t.Errorf("auth.json mode = %o, want 0600", perm)
	}
	authRaw, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("read auth.json: %v", err)
	}
	assertNoSecrets(t, "auth.json", string(authRaw), secretPassword)
	var authDoc struct {
		Version  int `json:"version"`
		Accounts map[string]struct {
			Name  string `json:"name"`
			Email string `json:"email"`
			Scope string `json:"scope"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(authRaw, &authDoc); err != nil {
		t.Fatalf("parse auth.json: %v\nraw: %s", err, string(authRaw))
	}
	acct := authDoc.Accounts["https://r2ware.dev"]
	if authDoc.Version != 1 || acct.Name != "Ada Lovelace" || acct.Email != "ada@example.com" || acct.Scope != "preview" {
		t.Fatalf("unexpected auth.json contents: %+v", authDoc)
	}

	// Verify human output uses PRD §9 language and leaks no secrets.
	for _, want := range []string{
		"✓ Installing required tools",
		"✓ Connecting to your account",
		"Signed in to https://r2ware.dev.",
		"Account: Ada Lovelace <ada@example.com>",
		"Access: Shared Preview (Live Website protected)",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("login stdout missing %q:\n%s", want, stdout)
		}
	}
	assertNoRoutineJargon(t, "login stdout", stdout)
	assertNoSecrets(t, "login stdout", stdout, secretPassword)

	// Confirm ZERO shell RC files were created or modified.
	assertNoShellRCFiles(t, homeDir)

	// 2. Second run on the SAME minimal PATH (still without mise/git in caller PATH):
	// pfly must resolve ~/.local/bin/mise and shims automatically and reuse them (AC #3).
	stdout2, stderr2, code2 := runPfly(t, env, homeDir, "login", "--origin", "https://r2ware.dev", "--headless")
	if code2 != 0 {
		t.Fatalf("second pfly login failed (exit %d):\nstdout:\n%s\nstderr:\n%s", code2, stdout2, stderr2)
	}
	if got := installerHits.Load(); got != 1 {
		t.Errorf("mise installer should not be re-downloaded on second run; hits = %d", got)
	}
	traceAfterBytes, err := os.ReadFile(traceFile)
	if err != nil {
		t.Fatalf("read traceFile after second login: %v", err)
	}
	traceAfter := string(traceAfterBytes)
	if count := strings.Count(traceAfter, "mise use -g github:Anchorpoint-Software/git-dist"); count != 1 {
		t.Errorf("git-dist should only be installed once; count = %d", count)
	}
	if count := strings.Count(traceAfter, "mise use -g github:reidransom/git-credential-r2ware"); count != 1 {
		t.Errorf("git-credential-r2ware should only be installed once; count = %d", count)
	}
	assertNoShellRCFiles(t, homeDir)

	// 3. Verify `pfly open` also resolves bootstrapped mise + git shims on the same minimal PATH.
	previewSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer previewSrv.Close()

	miseTOML := fmt.Sprintf(`[tasks.preview]
run = '''printf '{"url":%q}\n''''

[tasks.status]
run = '''printf '{"local_preview":{"running":true,"url":%q}}\n''''

[tasks.deploy]
run = "exit 99"
`, previewSrv.URL, previewSrv.URL)

	bareRepo := createBareWebsiteRepo(t, realGit, env, "bootstrapped-site", miseTOML)
	workParent := t.TempDir()
	openOut, openErr, openCode := runPfly(t, env, workParent, "open", bareRepo, "--no-browser")
	if openCode != 0 {
		t.Fatalf("pfly open on minimal PATH failed (exit %d):\nstdout:\n%s\nstderr:\n%s", openCode, openOut, openErr)
	}
	if !strings.Contains(openOut, "Local Preview: "+previewSrv.URL) {
		t.Errorf("pfly open stdout missing preview URL %q:\n%s", previewSrv.URL, openOut)
	}
	assertNoRoutineJargon(t, "clean-env open stdout", openOut)
	assertNoShellRCFiles(t, homeDir)

	// 4. Verify `pfly logout` resolves git-credential-r2ware from shims on minimal PATH and is idempotent.
	outLogout1, errLogout1, codeLogout1 := runPfly(t, env, homeDir, "logout", "--origin", "https://r2ware.dev")
	if codeLogout1 != 0 {
		t.Fatalf("first pfly logout failed (exit %d): stdout=%q stderr=%q", codeLogout1, outLogout1, errLogout1)
	}
	assertNoRoutineJargon(t, "logout stdout", outLogout1)
	outLogout2, errLogout2, codeLogout2 := runPfly(t, env, homeDir, "logout", "--origin", "https://r2ware.dev")
	if codeLogout2 != 0 {
		t.Fatalf("second (idempotent) pfly logout failed (exit %d): stdout=%q stderr=%q", codeLogout2, outLogout2, errLogout2)
	}
	authAfterLogout, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("read auth.json after logout: %v", err)
	}
	if strings.Contains(string(authAfterLogout), "https://r2ware.dev") {
		t.Errorf("auth.json still contains origin after logout:\n%s", string(authAfterLogout))
	}
}

func TestE2E_IdempotencyLoginOpenPreview(t *testing.T) {
	realGit, realMise := requireHostTools(t)

	homeDir := t.TempDir()
	shimsDir := filepath.Join(homeDir, ".local", "share", "mise", "shims")
	if err := os.MkdirAll(shimsDir, 0o755); err != nil {
		t.Fatalf("mkdir shimsDir: %v", err)
	}

	traceFile := filepath.Join(t.TempDir(), "idempotency-trace.log")
	helperScript := mockCredentialHelperScript(traceFile, "Grace Hopper", "grace@example.com", "publish", "r2g_idempotency_secret_555")
	if err := os.WriteFile(filepath.Join(shimsDir, "git-credential-r2ware"), []byte(helperScript), 0o755); err != nil {
		t.Fatalf("write mock helper: %v", err)
	}

	// Provide host git and mise on PATH alongside minimal POSIX utilities.
	pathDirs := []string{
		filepath.Dir(realMise),
		filepath.Dir(realGit),
		createMinimalPathBin(t),
	}
	env := isolatedEnv(t, homeDir, strings.Join(pathDirs, string(os.PathListSeparator)))

	// Pre-seed another host's credential helper to confirm host-scoped isolation.
	runGitOrFail(t, realGit, env, homeDir, "config", "--global", "credential.https://github.com.helper", "store")

	// 1. Run `pfly login` twice consecutively.
	for i := 1; i <= 2; i++ {
		stdout, stderr, code := runPfly(t, env, homeDir, "login", "--origin", "https://r2ware.dev", "--headless")
		if code != 0 {
			t.Fatalf("pfly login run #%d failed (exit %d):\nstdout:\n%s\nstderr:\n%s", i, code, stdout, stderr)
		}
		if stderr != "" {
			t.Errorf("pfly login run #%d unexpected stderr:\n%s", i, stderr)
		}
	}

	// Confirm zero duplicate credential.<origin>.helper entries and untouched github.com config.
	r2Helpers := readGitConfigAll(t, realGit, env, "credential.https://r2ware.dev.helper")
	if !slices.Equal(r2Helpers, []string{"", "r2ware"}) {
		t.Fatalf("credential.https://r2ware.dev.helper after 2 logins = %#v, want [\"\", \"r2ware\"]", r2Helpers)
	}
	ghHelpers := readGitConfigAll(t, realGit, env, "credential.https://github.com.helper")
	if !slices.Equal(ghHelpers, []string{"store"}) {
		t.Fatalf("credential.https://github.com.helper was modified: %#v, want [\"store\"]", ghHelpers)
	}

	// 2. Create a bare repo without pfly.toml (AC #14) and run `pfly open` twice consecutively.
	previewSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer previewSrv.Close()

	deployMarker := filepath.Join(t.TempDir(), "deploy-invoked")
	miseTOML := fmt.Sprintf(`[tasks.preview]
description = "Start Local Preview"
run = '''
echo "starting local preview" >&2
printf '{"url":%q}\n'
'''

[tasks.status]
description = "Inspect website status"
run = '''
printf '{"local_preview":{"running":true,"url":%q},"shared_preview":null,"live_website":null}\n'
'''

[tasks.deploy]
description = "Deploy website"
run = '''
touch %q
printf '{"url":"https://example.com","branch":"preview","environment":"preview"}\n'
'''
`, previewSrv.URL, previewSrv.URL, deployMarker)

	bareRepo := createBareWebsiteRepo(t, realGit, env, "acme-site", miseTOML)
	workParent := t.TempDir()

	openOut1, openErr1, openCode1 := runPfly(t, env, workParent, "open", bareRepo, "--no-browser")
	if openCode1 != 0 {
		t.Fatalf("pfly open #1 failed (exit %d):\nstdout:\n%s\nstderr:\n%s", openCode1, openOut1, openErr1)
	}
	if openErr1 != "" {
		t.Errorf("pfly open #1 unexpected stderr:\n%s", openErr1)
	}

	clonedDir := filepath.Join(workParent, "acme-site")
	if _, err := os.Stat(filepath.Join(clonedDir, "pfly.toml")); !os.IsNotExist(err) {
		t.Fatalf("unexpected pfly.toml in fixture repo")
	}
	if branch := runGitOrFail(t, realGit, env, clonedDir, "symbolic-ref", "--short", "HEAD"); branch != "preview" {
		t.Fatalf("branch after open #1 = %q, want preview", branch)
	}

	// Introduce both tracked modification and untracked local file to confirm preservation.
	editedHeadline := "# Updated Homepage Headline\n"
	indexPath := filepath.Join(clonedDir, "index.md")
	if err := os.WriteFile(indexPath, []byte(editedHeadline), 0o644); err != nil {
		t.Fatalf("write index.md edit: %v", err)
	}
	draftPath := filepath.Join(clonedDir, "local-draft.txt")
	draftContent := "owner draft notes\n"
	if err := os.WriteFile(draftPath, []byte(draftContent), 0o644); err != nil {
		t.Fatalf("write local-draft.txt: %v", err)
	}

	// Run `pfly open` a second time; it must reuse ./acme-site and preserve all local edits.
	openOut2, openErr2, openCode2 := runPfly(t, env, workParent, "open", bareRepo, "--no-browser", "--json")
	if openCode2 != 0 {
		t.Fatalf("pfly open #2 failed (exit %d):\nstdout:\n%s\nstderr:\n%s", openCode2, openOut2, openErr2)
	}
	if openErr2 != "" {
		t.Errorf("pfly open #2 --json unexpected stderr:\n%s", openErr2)
	}
	var openJSON map[string]any
	if err := json.Unmarshal([]byte(openOut2), &openJSON); err != nil {
		t.Fatalf("pfly open #2 invalid JSON: %v\nraw:\n%s", err, openOut2)
	}
	if openJSON["ok"] != true || openJSON["command"] != "open" || openJSON["workspace"] != clonedDir ||
		openJSON["branch"] != "preview" || openJSON["local_preview_url"] != previewSrv.URL ||
		openJSON["live_website_changed"] != false {
		t.Errorf("unexpected open #2 JSON payload: %+v", openJSON)
	}

	// Verify tracked edit and untracked file were preserved intact.
	if got, err := os.ReadFile(indexPath); err != nil || string(got) != editedHeadline {
		t.Fatalf("index.md after open #2 = %q (err=%v), want %q", string(got), err, editedHeadline)
	}
	if got, err := os.ReadFile(draftPath); err != nil || string(got) != draftContent {
		t.Fatalf("local-draft.txt after open #2 = %q (err=%v), want %q", string(got), err, draftContent)
	}

	// 3. Run `pfly preview` twice consecutively inside ./acme-site (human mode + JSON mode).
	prevOut1, prevErr1, prevCode1 := runPfly(t, env, clonedDir, "preview", "--no-browser")
	if prevCode1 != 0 {
		t.Fatalf("pfly preview #1 failed (exit %d):\nstdout:\n%s\nstderr:\n%s", prevCode1, prevOut1, prevErr1)
	}
	if prevErr1 != "" {
		t.Errorf("pfly preview #1 unexpected stderr:\n%s", prevErr1)
	}
	assertNoRoutineJargon(t, "preview #1 stdout", prevOut1)

	prevOut2, prevErr2, prevCode2 := runPfly(t, env, clonedDir, "preview", "--no-browser", "--json")
	if prevCode2 != 0 {
		t.Fatalf("pfly preview #2 failed (exit %d):\nstdout:\n%s\nstderr:\n%s", prevCode2, prevOut2, prevErr2)
	}
	if prevErr2 != "" {
		t.Errorf("pfly preview #2 --json unexpected stderr:\n%s", prevErr2)
	}
	var previewJSON map[string]any
	if err := json.Unmarshal([]byte(prevOut2), &previewJSON); err != nil {
		t.Fatalf("pfly preview #2 invalid JSON: %v\nraw:\n%s", err, prevOut2)
	}
	if previewJSON["ok"] != true || previewJSON["command"] != "preview" || previewJSON["workspace"] != clonedDir ||
		previewJSON["branch"] != "preview" || previewJSON["local_preview_url"] != previewSrv.URL ||
		previewJSON["live_website_changed"] != false {
		t.Errorf("unexpected preview #2 JSON payload: %+v", previewJSON)
	}

	// Confirm edits remain intact, branch stays preview, and deploy was never invoked.
	if got, err := os.ReadFile(indexPath); err != nil || string(got) != editedHeadline {
		t.Fatalf("index.md after preview #2 = %q (err=%v), want %q", string(got), err, editedHeadline)
	}
	if branch := runGitOrFail(t, realGit, env, clonedDir, "symbolic-ref", "--short", "HEAD"); branch != "preview" {
		t.Fatalf("branch after preview #2 = %q, want preview", branch)
	}
	if _, err := os.Stat(deployMarker); !os.IsNotExist(err) {
		t.Fatalf("deploy task must never be invoked by open or preview")
	}
}

func copyTreeReadOnly(t *testing.T, src, dst string) {
	t.Helper()
	info, err := os.Stat(src)
	if err != nil {
		t.Fatalf("stat %s: %v", src, err)
	}
	if !info.IsDir() {
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatalf("read %s: %v", src, err)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(dst), err)
		}
		if err := os.WriteFile(dst, data, info.Mode().Perm()); err != nil {
			t.Fatalf("write %s: %v", dst, err)
		}
		return
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dst, err)
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatalf("readdir %s: %v", src, err)
	}
	for _, entry := range entries {
		copyTreeReadOnly(t, filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name()))
	}
}

func allocateFreeLoopbackPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func buildStaticPreviewServerBinary(t *testing.T) string {
	t.Helper()
	srcDir := t.TempDir()
	mainGo := `package main

import (
	"flag"
	"log"
	"net/http"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:0", "listen address")
	dir := flag.String("dir", ".", "directory to serve")
	flag.Parse()
	log.Fatal(http.ListenAndServe(*addr, http.FileServer(http.Dir(*dir))))
}
`
	if err := os.WriteFile(filepath.Join(srcDir, "main.go"), []byte(mainGo), 0o644); err != nil {
		t.Fatalf("write fallback server main.go: %v", err)
	}
	binPath := filepath.Join(srcDir, "static-preview-server")
	cmd := exec.Command("go", "build", "-o", binPath, filepath.Join(srcDir, "main.go"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fallback preview server: %v\n%s", err, string(out))
	}
	return binPath
}

func stopPIDFileProcess(t *testing.T, pidFile string) {
	t.Helper()
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		t.Logf("warning: read pidFile %s: %v", pidFile, err)
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	_ = proc.Signal(syscall.SIGTERM)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := proc.Signal(syscall.Signal(0)); err != nil {
			_ = os.Remove(pidFile)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = proc.Signal(syscall.SIGKILL)
	_ = os.Remove(pidFile)
}

func TestE2E_DoctorContractValidation(t *testing.T) {
	realGit, realMise := requireHostTools(t)

	homeDir := t.TempDir()
	pathDirs := []string{
		filepath.Dir(realMise),
		filepath.Dir(realGit),
		createMinimalPathBin(t),
	}
	// Include curl/nc if available in standard system dirs for shell wait loop.
	if curlPath, err := exec.LookPath("curl"); err == nil {
		pathDirs = append(pathDirs, filepath.Dir(curlPath))
	}
	env := isolatedEnv(t, homeDir, strings.Join(pathDirs, string(os.PathListSeparator)))

	// Create a temp copy of a Jigyll-style site modeled on /home/reid/sites/expfly (read-only copy).
	siteDir := filepath.Join(t.TempDir(), "expfly-copy")
	if err := os.MkdirAll(siteDir, 0o755); err != nil {
		t.Fatalf("mkdir siteDir: %v", err)
	}

	expflyRef := "/home/reid/sites/expfly"
	copiedFromExpfly := false
	if _, err := os.Stat(filepath.Join(expflyRef, "_config.yml")); err == nil {
		for _, item := range []string{"_config.yml", "_layouts", "assets", "index.md", "404.html"} {
			if _, statErr := os.Stat(filepath.Join(expflyRef, item)); statErr == nil {
				copyTreeReadOnly(t, filepath.Join(expflyRef, item), filepath.Join(siteDir, item))
			}
		}
		copiedFromExpfly = true
	} else {
		if err := os.WriteFile(filepath.Join(siteDir, "_config.yml"), []byte("title: Fixture Site\n"), 0o644); err != nil {
			t.Fatalf("write _config.yml: %v", err)
		}
		if err := os.MkdirAll(filepath.Join(siteDir, "_layouts"), 0o755); err != nil {
			t.Fatalf("mkdir _layouts: %v", err)
		}
		if err := os.WriteFile(filepath.Join(siteDir, "_layouts", "default.html"), []byte("<!doctype html><html><body>{{ content }}</body></html>\n"), 0o644); err != nil {
			t.Fatalf("write default.html: %v", err)
		}
		if err := os.WriteFile(filepath.Join(siteDir, "index.md"), []byte("---\nlayout: default\ntitle: Home\n---\n<h1>Hello Fixture</h1>\n"), 0o644); err != nil {
			t.Fatalf("write index.md: %v", err)
		}
	}

	port := allocateFreeLoopbackPort(t)
	previewURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	runtimeDir := t.TempDir()
	pidFile := filepath.Join(runtimeDir, "preview.pid")
	logFile := filepath.Join(runtimeDir, "preview.log")
	deployMarker := filepath.Join(runtimeDir, "deploy-was-invoked")

	t.Cleanup(func() {
		stopPIDFileProcess(t, pidFile)
	})

	// Use real `jigyll serve` when available on host; fall back to tiny Go static HTTP server.
	var startServerCmd string
	if jigyllPath, err := exec.LookPath("jigyll"); err == nil {
		t.Logf("using real jigyll binary at %s (expfly_ref_copied=%v)", jigyllPath, copiedFromExpfly)
		startServerCmd = fmt.Sprintf(`%q serve --host 127.0.0.1 --port %d </dev/null >%q 2>&1 &`, jigyllPath, port, logFile)
	} else {
		fallbackBin := buildStaticPreviewServerBinary(t)
		t.Logf("jigyll not on PATH; using compiled static preview server at %s", fallbackBin)
		startServerCmd = fmt.Sprintf(`%q -addr 127.0.0.1:%d -dir . </dev/null >%q 2>&1 &`, fallbackBin, port, logFile)
	}

	miseTOML := fmt.Sprintf(`[tasks.preview]
description = "Start Local Preview"
run = '''
#!/usr/bin/env bash
set -euo pipefail
PID_FILE=%q
URL=%q

if [ -f "$PID_FILE" ] && kill -0 "$(cat "$PID_FILE")" 2>/dev/null; then
  echo "reusing running Local Preview server" >&2
  printf '{"url":"%%s"}\n' "$URL"
  exit 0
fi

echo "starting background Local Preview server on $URL" >&2
%s
SERVER_PID=$!
echo "$SERVER_PID" > "$PID_FILE"

ready=0
for _ in $(seq 1 50); do
  if (exec 3<>/dev/tcp/127.0.0.1/%d) 2>/dev/null; then
    exec 3>&-
    ready=1
    break
  fi
  sleep 0.1
done
if [ "$ready" -ne 1 ]; then
  echo "Local Preview server did not become ready in time" >&2
  exit 1
fi

printf '{"url":"%%s"}\n' "$URL"
'''

[tasks.local-status]
description = "Inspect Local Preview status"
run = '''
#!/usr/bin/env bash
set -euo pipefail
PID_FILE=%q
URL=%q
echo "checking Local Preview status" >&2
if [ -f "$PID_FILE" ] && kill -0 "$(cat "$PID_FILE")" 2>/dev/null; then
  printf '{"running":true,"url":"%%s"}\n' "$URL"
else
  printf '{"running":false}\n'
fi
'''

[tasks.remote-status]
description = "Inspect remote website status"
run = '''
#!/usr/bin/env bash
set -euo pipefail
echo "checking remote status" >&2
printf '{"shared_preview":null,"live_website":null}\n'
'''

[tasks.deploy]
description = "Deploy website"
run = '''
#!/usr/bin/env bash
set -euo pipefail
touch %q
printf '{"url":"https://expfly-preview.r2ware.app","branch":"preview","environment":"preview"}\n'
'''
`, pidFile, previewURL, startServerCmd, port, pidFile, previewURL, deployMarker)

	if err := os.WriteFile(filepath.Join(siteDir, "mise.toml"), []byte(miseTOML), 0o644); err != nil {
		t.Fatalf("write mise.toml: %v", err)
	}

	gitEnv := append(slices.Clone(env),
		"GIT_AUTHOR_NAME=Site Dev",
		"GIT_AUTHOR_EMAIL=dev@example.com",
		"GIT_COMMITTER_NAME=Site Dev",
		"GIT_COMMITTER_EMAIL=dev@example.com",
	)
	runGitOrFail(t, realGit, gitEnv, siteDir, "init", "--initial-branch=main")
	runGitOrFail(t, realGit, gitEnv, siteDir, "add", ".")
	runGitOrFail(t, realGit, gitEnv, siteDir, "commit", "-m", "initial compliant site")

	origin := t.TempDir()
	runGitOrFail(t, realGit, gitEnv, origin, "init", "--bare", "--initial-branch=main")
	runGitOrFail(t, realGit, gitEnv, siteDir, "remote", "add", "origin", origin)
	runGitOrFail(t, realGit, gitEnv, siteDir, "push", "-u", "origin", "main")

	// Confirm no pfly.toml exists (AC #14).
	if _, err := os.Stat(filepath.Join(siteDir, "pfly.toml")); !os.IsNotExist(err) {
		t.Fatalf("compliant fixture must not require pfly.toml")
	}

	// 1. Run `pfly doctor` in default human mode.
	docOut, docErr, docCode := runPfly(t, env, siteDir, "doctor", "--timeout", "15s")
	if docCode != 0 {
		logData, _ := os.ReadFile(logFile)
		t.Fatalf("pfly doctor failed (exit %d):\nstdout:\n%s\nstderr:\n%s\nserver log:\n%s", docCode, docOut, docErr, string(logData))
	}
	if docErr != "" {
		t.Errorf("pfly doctor unexpected stderr:\n%s", docErr)
	}
	expectedChecks := []string{"git_repo", "remote_main", "mise_toml", "mise_install", "required_tasks", "task_preview", "task_local_status", "task_remote_status"}
	for _, checkName := range expectedChecks {
		if !strings.Contains(docOut, "✓ "+checkName+":") {
			t.Errorf("pfly doctor stdout missing passing check %q:\n%s", checkName, docOut)
		}
	}
	if !strings.Contains(docOut, "All repository checks passed.") {
		t.Errorf("pfly doctor stdout missing summary:\n%s", docOut)
	}

	// 2. Run `pfly doctor --json` (reusing the running preview server).
	docJSONOut, docJSONErr, docJSONCode := runPfly(t, env, siteDir, "doctor", "--json", "--timeout", "15s")
	if docJSONCode != 0 {
		t.Fatalf("pfly doctor --json failed (exit %d):\nstdout:\n%s\nstderr:\n%s", docJSONCode, docJSONOut, docJSONErr)
	}
	if docJSONErr != "" {
		t.Errorf("pfly doctor --json unexpected stderr:\n%s", docJSONErr)
	}
	var docResp struct {
		OK              bool   `json:"ok"`
		Command         string `json:"command"`
		RepoRoot        string `json:"repo_root"`
		LocalPreviewURL string `json:"local_preview_url"`
		Checks          []struct {
			Name    string `json:"name"`
			Passed  bool   `json:"passed"`
			Message string `json:"message"`
			Hint    string `json:"hint"`
		} `json:"checks"`
	}
	if err := json.Unmarshal([]byte(docJSONOut), &docResp); err != nil {
		t.Fatalf("pfly doctor --json invalid JSON: %v\nraw:\n%s", err, docJSONOut)
	}
	if !docResp.OK || docResp.Command != "doctor" || docResp.LocalPreviewURL != previewURL || len(docResp.Checks) != len(expectedChecks) {
		t.Fatalf("unexpected doctor --json payload: %+v", docResp)
	}
	for i, wantName := range expectedChecks {
		if docResp.Checks[i].Name != wantName || !docResp.Checks[i].Passed {
			t.Errorf("check[%d] = %+v, want %q passed=true", i, docResp.Checks[i], wantName)
		}
	}

	// 3. Confirm the Local Preview HTTP server actually responds HTTP 200 with HTML content.
	resp, err := http.Get(previewURL + "/")
	if err != nil {
		t.Fatalf("GET %s/ failed: %v", previewURL, err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET %s/ status = %d, want 200", previewURL, resp.StatusCode)
	}
	if !strings.Contains(strings.ToLower(string(body)), "<html") {
		t.Errorf("GET %s/ expected HTML response, got:\n%s", previewURL, string(body))
	}

	// 4. Confirm `deploy` was NEVER invoked and Git branch remained `main`.
	if _, err := os.Stat(deployMarker); !os.IsNotExist(err) {
		t.Fatalf("pfly doctor MUST NEVER invoke mise run deploy")
	}
	if branch := runGitOrFail(t, realGit, env, siteDir, "symbolic-ref", "--short", "HEAD"); branch != "main" {
		t.Fatalf("pfly doctor mutated git branch to %q, want main", branch)
	}

	// 5. Stop the background preview server and verify cleanup succeeded (port closed).
	stopPIDFileProcess(t, pidFile)
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Errorf("expected pidFile %s removed after cleanup", pidFile)
	}
	conn, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 500*time.Millisecond)
	if dialErr == nil {
		_ = conn.Close()
		t.Errorf("background preview server still listening on 127.0.0.1:%d after cleanup", port)
	}

	// 6. Verify `pfly doctor` fails accurately with remediation hints on a non-compliant repo.
	badDir := filepath.Join(t.TempDir(), "non-compliant")
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatalf("mkdir badDir: %v", err)
	}
	badMise := `[tasks.preview]
run = '''
echo "unwanted noise on stdout"
printf '{"url":"http://127.0.0.1:4000"}\n'
'''

[tasks.deploy]
run = "echo deploy"
`
	if err := os.WriteFile(filepath.Join(badDir, "mise.toml"), []byte(badMise), 0o644); err != nil {
		t.Fatalf("write bad mise.toml: %v", err)
	}
	runGitOrFail(t, realGit, gitEnv, badDir, "init", "--initial-branch=main")
	runGitOrFail(t, realGit, gitEnv, badDir, "add", ".")
	runGitOrFail(t, realGit, gitEnv, badDir, "commit", "-m", "non-compliant site")

	badOut, badErr, badCode := runPfly(t, env, badDir, "doctor", "--timeout", "10s")
	if badCode != 1 || badErr != "" || !strings.Contains(badOut, "✗ required_tasks:") ||
		!strings.Contains(badOut, "Hint: Define [tasks.local-status], [tasks.remote-status] in root mise.toml.") {
		t.Fatalf("missing doctor remediation: exit %d stdout=%q stderr=%q", badCode, badOut, badErr)
	}

	badOut, badErr, badCode = runPfly(t, env, badDir, "doctor", "--json", "--timeout", "10s")
	if badCode == 0 {
		t.Fatalf("expected non-zero exit code for non-compliant repo, stdout=%q", badOut)
	}
	if badErr != "" {
		t.Errorf("expected empty stderr for doctor --json failure, got:\n%s", badErr)
	}
	var badResp struct {
		OK     bool `json:"ok"`
		Checks []struct {
			Name   string `json:"name"`
			Passed bool   `json:"passed"`
			Hint   string `json:"hint"`
		} `json:"checks"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(badOut), &badResp); err != nil {
		t.Fatalf("non-compliant doctor --json invalid JSON: %v\nraw:\n%s", err, badOut)
	}
	if badResp.OK || badResp.Error == nil || badResp.Error.Code != "doctor_failed" {
		t.Fatalf("unexpected non-compliant doctor --json response: %+v", badResp)
	}
}

func TestE2E_OutputAndRedactionAudit(t *testing.T) {
	realGit, realMise := requireHostTools(t)

	dashSecret := "e2e-dash-api-secret-value-424242"
	pwSecret := "e2e_git_password_secret_xyz"
	r2gSecret := "r2g_e2e_access_token_secret_111"
	r2rSecret := "r2r_e2e_refresh_token_secret_222"
	bearerSecret := "e2e_bearer_jwt_secret_333"
	allSecrets := []string{dashSecret, pwSecret, r2gSecret, r2rSecret, bearerSecret}

	homeDir := t.TempDir()
	shimsDir := filepath.Join(homeDir, ".local", "share", "mise", "shims")
	if err := os.MkdirAll(shimsDir, 0o755); err != nil {
		t.Fatalf("mkdir shimsDir: %v", err)
	}

	// Mock git-credential-r2ware that emits realistic notices containing secret patterns
	// (controlled by E2E_AUTH_MODE=ok|fail) so we can audit redaction on both success and failure.
	helperScript := fmt.Sprintf(`#!/bin/sh
set -eu
case "${1:-}" in
  get)
    cat >/dev/null
    if [ "${E2E_AUTH_MODE:-ok}" = "fail" ]; then
      echo "auth failed: Authorization: Bearer %s password=%s token=%s DASH_API_TOKEN=%s" >&2
      exit 1
    fi
    echo "notice: Authorization: Bearer %s token=%s DASH_API_TOKEN=%s" >&2
    printf 'protocol=https\nhost=r2ware.dev\nusername=git\npassword=%s\n\n'
    ;;
  whoami)
    printf '{"origin":"https://r2ware.dev","name":"Linus Dev","email":"linus@example.com","scope":"preview"}\n'
    ;;
  sign-out)
    if [ "${E2E_AUTH_MODE:-ok}" = "fail" ]; then
      echo "sign-out failed: password=%s" >&2
      exit 1
    fi
    exit 0
    ;;
  *)
    exit 1
    ;;
esac
`, bearerSecret, pwSecret, r2gSecret, dashSecret, bearerSecret, r2rSecret, dashSecret, pwSecret, pwSecret)

	if err := os.WriteFile(filepath.Join(shimsDir, "git-credential-r2ware"), []byte(helperScript), 0o755); err != nil {
		t.Fatalf("write audit helper: %v", err)
	}

	pathDirs := []string{
		filepath.Dir(realMise),
		filepath.Dir(realGit),
		createMinimalPathBin(t),
	}
	baseEnv := isolatedEnv(t, homeDir, strings.Join(pathDirs, string(os.PathListSeparator)),
		"DASH_API_TOKEN="+dashSecret,
	)

	// 1. Audit `pfly login` success in default, --json, and --json --verbose modes.
	t.Run("login success redaction and terminology", func(t *testing.T) {
		outH, errH, codeH := runPfly(t, baseEnv, homeDir, "login", "--origin", "https://r2ware.dev", "--headless")
		if codeH != 0 {
			t.Fatalf("login default failed (exit %d): stdout=%q stderr=%q", codeH, outH, errH)
		}
		assertNoRoutineJargon(t, "login default stdout", outH)
		assertNoSecrets(t, "login default stdout", outH, allSecrets...)
		assertNoSecrets(t, "login default stderr", errH, allSecrets...)
		if !strings.Contains(errH, "[REDACTED]") {
			t.Errorf("expected redacted notice on stderr, got:\n%s", errH)
		}

		outJV, errJV, codeJV := runPfly(t, baseEnv, homeDir, "login", "--origin", "https://r2ware.dev", "--headless", "--json", "--verbose")
		if codeJV != 0 {
			t.Fatalf("login --json --verbose failed (exit %d): stdout=%q stderr=%q", codeJV, outJV, errJV)
		}
		lines := strings.Split(strings.TrimSpace(outJV), "\n")
		if len(lines) != 1 {
			t.Fatalf("expected 1 JSON line on stdout, got %d:\n%s", len(lines), outJV)
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(lines[0]), &doc); err != nil {
			t.Fatalf("login --json --verbose stdout invalid JSON: %v\nraw:\n%s", err, outJV)
		}
		if doc["ok"] != true || doc["command"] != "login" {
			t.Errorf("unexpected login JSON envelope: %+v", doc)
		}
		if !strings.Contains(errJV, "[verbose]") {
			t.Errorf("expected [verbose] diagnostics on stderr, got:\n%s", errJV)
		}
		assertNoSecrets(t, "login --json --verbose stdout", outJV, allSecrets...)
		assertNoSecrets(t, "login --json --verbose stderr", errJV, allSecrets...)
	})

	// 2. Audit `pfly login` failure in default human mode, --json mode, and --verbose mode.
	t.Run("login failure redaction across all modes", func(t *testing.T) {
		failEnv := append(slices.Clone(baseEnv), "E2E_AUTH_MODE=fail")

		outH, errH, codeH := runPfly(t, failEnv, homeDir, "login", "--origin", "https://r2ware.dev", "--headless")
		if codeH == 0 {
			t.Fatalf("expected login failure exit code != 0")
		}
		if outH != "" {
			t.Errorf("expected empty stdout on human failure, got:\n%s", outH)
		}
		if !strings.Contains(errH, "Error: Could not connect to your account.") {
			t.Errorf("expected human-friendly error on stderr, got:\n%s", errH)
		}
		assertNoSecrets(t, "login fail human stderr", errH, allSecrets...)

		outJ, errJ, codeJ := runPfly(t, failEnv, homeDir, "login", "--origin", "https://r2ware.dev", "--headless", "--json", "--verbose")
		if codeJ == 0 {
			t.Fatalf("expected login --json failure exit code != 0")
		}
		var envErr struct {
			OK      bool   `json:"ok"`
			Command string `json:"command"`
			Error   struct {
				Code    string `json:"code"`
				Message string `json:"message"`
				Details string `json:"details"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(outJ), &envErr); err != nil {
			t.Fatalf("login failure --json invalid JSON: %v\nraw:\n%s", err, outJ)
		}
		if envErr.OK || envErr.Command != "login" || envErr.Error.Code != "login_failed" {
			t.Errorf("unexpected login failure JSON envelope: %+v", envErr)
		}
		if !strings.Contains(envErr.Error.Details, "[REDACTED]") {
			t.Errorf("expected [REDACTED] in JSON error details, got: %q", envErr.Error.Details)
		}
		assertNoSecrets(t, "login fail --json stdout", outJ, allSecrets...)
		assertNoSecrets(t, "login fail --json --verbose stderr", errJ, allSecrets...)
	})

	t.Run("logout failure redaction across all modes", func(t *testing.T) {
		env := append(slices.Clone(baseEnv), "E2E_AUTH_MODE=fail")
		for _, flags := range [][]string{nil, {"--verbose"}, {"--json"}, {"--json", "--verbose"}} {
			out, diag, exit := runPfly(t, env, homeDir, append([]string{"logout"}, flags...)...)
			assertNoSecrets(t, "logout", out+diag, allSecrets...)
			verbose := slices.Contains(flags, "--verbose")
			if exit != 1 || strings.Contains(diag, "[verbose]") != verbose {
				t.Fatalf("logout %v: exit %d stdout=%q stderr=%q", flags, exit, out, diag)
			}
			if slices.Contains(flags, "--json") {
				var r result
				if err := json.Unmarshal([]byte(out), &r); err != nil || (!verbose && diag != "") {
					t.Fatalf("logout %v: stdout=%q stderr=%q", flags, out, diag)
				}
				r.check(t, result{"ok": false, "command": "logout"})
				failure := r.section(t, "error")
				failure.check(t, result{"code": "logout_failed"})
				if !strings.Contains(failure["details"].(string), "password=[REDACTED]") {
					t.Fatalf("missing sign-out diagnostic: %v", failure)
				}
			} else if out != "" || !strings.Contains(diag, "Could not sign out of your account. Check your connection") ||
				strings.Contains(diag, "sign-out failed: password=[REDACTED]") != verbose {
				t.Fatalf("logout %v: stdout=%q stderr=%q", flags, out, diag)
			}
		}
	})

	// 3. Audit `pfly open` & `pfly preview` success and failure (preview stderr secrets + dirty worktree).
	t.Run("open and preview success and failure audit", func(t *testing.T) {
		previewSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer previewSrv.Close()

		miseTOML := fmt.Sprintf(`[tasks.preview]
run = '''
if [ "${E2E_PREVIEW_FAIL:-0}" = "1" ]; then
  echo "preview crash: Authorization: Bearer %s password=%s token=%s token2=%s env=%s" >&2
  exit 1
fi
echo "debug: Authorization: Bearer %s password=%s token=%s env=%s" >&2
printf '{"url":%q}\n'
'''

[tasks.status]
run = '''printf '{"local_preview":{"running":true,"url":%q}}\n''''

[tasks.deploy]
run = "exit 99"
`, bearerSecret, pwSecret, r2gSecret, r2rSecret, dashSecret,
			bearerSecret, pwSecret, r2gSecret, dashSecret,
			previewSrv.URL, previewSrv.URL)

		bareRepo := createBareWebsiteRepo(t, realGit, baseEnv, "audit-site", miseTOML)
		workParent := t.TempDir()

		// Success: default human mode `pfly open`.
		outOpen, errOpen, codeOpen := runPfly(t, baseEnv, workParent, "open", bareRepo, "--no-browser")
		if codeOpen != 0 {
			t.Fatalf("open failed (exit %d): stdout=%q stderr=%q", codeOpen, outOpen, errOpen)
		}
		if errOpen != "" {
			t.Errorf("expected empty stderr on default open success, got:\n%s", errOpen)
		}
		assertNoRoutineJargon(t, "open default stdout", outOpen)
		assertNoSecrets(t, "open default stdout", outOpen, allSecrets...)

		clonedDir := filepath.Join(workParent, "audit-site")

		// Success: `pfly preview --verbose` (verifies preview task stderr diagnostics are redacted).
		outPrevV, errPrevV, codePrevV := runPfly(t, baseEnv, clonedDir, "preview", "--no-browser", "--verbose")
		if codePrevV != 0 {
			t.Fatalf("preview --verbose failed (exit %d): stdout=%q stderr=%q", codePrevV, outPrevV, errPrevV)
		}
		assertNoRoutineJargon(t, "preview --verbose stdout", outPrevV)
		assertNoSecrets(t, "preview --verbose stdout", outPrevV, allSecrets...)
		assertNoSecrets(t, "preview --verbose stderr", errPrevV, allSecrets...)
		if !strings.Contains(errPrevV, "[verbose]") || !strings.Contains(errPrevV, "[REDACTED]") {
			t.Errorf("expected redacted [verbose] diagnostics on stderr, got:\n%s", errPrevV)
		}

		checkFailure := func(env []string, code, message, next, detail string) {
			t.Helper()
			human := "Error: " + message + " " + next + "\n"
			for _, flags := range [][]string{nil, {"--verbose"}, {"--json"}, {"--json", "--verbose"}} {
				out, diag, exit := runPfly(t, env, clonedDir, append([]string{"preview", "--no-browser"}, flags...)...)
				assertNoSecrets(t, code, out+diag, allSecrets...)
				verbose := slices.Contains(flags, "--verbose")
				if exit != 1 || strings.Contains(diag, "[verbose]") != verbose {
					t.Fatalf("%s %v: exit %d stdout=%q stderr=%q", code, flags, exit, out, diag)
				}
				if slices.Contains(flags, "--json") {
					var r result
					if err := json.Unmarshal([]byte(out), &r); err != nil || (!verbose && diag != "") || strings.Contains(diag, "Error:") {
						t.Fatalf("%s %v: stdout=%q stderr=%q", code, flags, out, diag)
					}
					r.check(t, result{"ok": false, "command": "preview"})
					failure := r.section(t, "error")
					failure.check(t, result{"code": code, "message": message})
					if details, _ := failure["details"].(string); !strings.Contains(details, detail) {
						t.Errorf("missing %q in details: %q", detail, details)
					}
				} else if out != "" || (!verbose && diag != human) ||
					(verbose && (!strings.Contains(diag, human) || strings.Count(diag, detail) != 1)) {
					t.Errorf("%s %v: stdout=%q stderr=%q", code, flags, out, diag)
				}
			}
		}
		checkFailure(append(slices.Clone(baseEnv), "E2E_PREVIEW_FAIL=1"), "preview_failed", "Could not start Local Preview.",
			"Ask the developer to check the Local Preview setup.", "preview crash: Authorization: Bearer [REDACTED]")

		// Failure: dirty worktree on main -> safe rejection with human message.
		runGitOrFail(t, realGit, baseEnv, clonedDir, "checkout", "main")
		if err := os.WriteFile(filepath.Join(clonedDir, "index.md"), []byte("# Dirty on main\n"), 0o644); err != nil {
			t.Fatalf("write dirty file: %v", err)
		}
		checkFailure(baseEnv, "dirty_worktree", "Your website has unsaved local changes.",
			"Save or set aside your edits before switching working versions.", "save, commit, or discard your local changes before switching branches")
		if runGitOrFail(t, realGit, baseEnv, clonedDir, "branch", "--show-current") != "main" ||
			runGitOrFail(t, realGit, baseEnv, clonedDir, "diff", "--name-only") != "index.md" {
			t.Fatal("preview switched working versions or lost the local edit")
		}
	})
}
