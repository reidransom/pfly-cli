package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

const (
	// DefaultMiseInstallURL is the official HTTPS installer URL for mise.
	DefaultMiseInstallURL = "https://mise.run"

	// EnvMiseInstallURL overrides DefaultMiseInstallURL (primarily for tests).
	EnvMiseInstallURL = "PFLY_MISE_INSTALL_URL"

	// GitDistBackend is the mise tool spec used to install portable Git.
	GitDistBackend = "github:Anchorpoint-Software/git-dist"

	// CredentialHelperBackend is the mise tool spec used to install git-credential-r2ware.
	CredentialHelperBackend = "github:reidransom/git-credential-r2ware"

	maxInstallerScriptBytes = 10 << 20 // 10 MiB
	darwinSystemGitPath     = "/usr/bin/git"
)

// ErrDistroGitRequired indicates Linux arm64 bootstrap could not find usable Git.
var ErrDistroGitRequired = errors.New("distro Git is required on Linux arm64")

// Options configures a Bootstrapper with injectable platform, filesystem, HTTP, and runner dependencies.
type Options struct {
	Runner     execx.Runner
	Printer    *output.Printer
	GOOS       string
	GOARCH     string
	Env        []string
	HomeDir    string
	HTTPClient *http.Client
	Stat       func(string) (os.FileInfo, error)
	MkdirAll   func(string, os.FileMode) error
	LookPath   func(file, pathEnv string) (string, error)
}

// BaseTools reports resolved paths and installation outcomes from EnsureBaseTools.
type BaseTools struct {
	MisePath      string
	GitPath       string
	MiseInstalled bool
	GitInstalled  bool
	EffectivePath string
}

// AuthHelperResult reports resolved paths and config outcomes from EnsureR2wareAuthHelper.
type AuthHelperResult struct {
	Origin          string
	HelperPath      string
	HelperInstalled bool
	ConfigUpdated   bool
}

// Bootstrapper ensures mise, functional Git, and the r2ware Git credential helper are installed
// and configured idempotently on macOS and Linux.
type Bootstrapper struct {
	runner       execx.Runner
	printer      *output.Printer
	goos         string
	goarch       string
	homeDir      string
	effectiveEnv []string
	effectivePth string
	miseShimsDir string
	httpClient   *http.Client
	stat         func(string) (os.FileInfo, error)
	mkdirAll     func(string, os.FileMode) error
	lookPathFn   func(file, pathEnv string) (string, error)
}

// New constructs a Bootstrapper with sane OS defaults for any omitted Options fields.
func New(opts Options) *Bootstrapper {
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opts.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}

	baseEnv := opts.Env
	if baseEnv == nil {
		if osRunner, ok := opts.Runner.(*execx.OSRunner); ok && osRunner != nil && osRunner.BaseEnv != nil {
			baseEnv = osRunner.BaseEnv
		} else {
			baseEnv = os.Environ()
		}
	}

	homeDir := opts.HomeDir
	if homeDir == "" {
		if v, ok := execx.EnvValue(baseEnv, "HOME"); ok && v != "" {
			homeDir = v
		} else if h, err := os.UserHomeDir(); err == nil {
			homeDir = h
		}
	}

	miseDataDir, _ := execx.EnvValue(baseEnv, "MISE_DATA_DIR")
	xdgDataHome, _ := execx.EnvValue(baseEnv, "XDG_DATA_HOME")
	currentPath, _ := execx.EnvValue(baseEnv, "PATH")
	effPath := execx.EffectivePath(homeDir, miseDataDir, xdgDataHome, currentPath)

	overrides := []string{"PATH=" + effPath}
	if homeDir != "" {
		overrides = append(overrides, "HOME="+homeDir)
	}
	effEnv := execx.MergeEnv(baseEnv, overrides...)

	runner := opts.Runner
	if runner == nil {
		runner = execx.NewOSRunner(effEnv)
	}

	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 60 * time.Second}
	}

	statFn := opts.Stat
	if statFn == nil {
		statFn = os.Stat
	}

	mkdirAllFn := opts.MkdirAll
	if mkdirAllFn == nil {
		mkdirAllFn = os.MkdirAll
	}

	return &Bootstrapper{
		runner:       runner,
		printer:      opts.Printer,
		goos:         goos,
		goarch:       goarch,
		homeDir:      homeDir,
		effectiveEnv: effEnv,
		effectivePth: effPath,
		miseShimsDir: execx.MiseShimsDir(homeDir, miseDataDir, xdgDataHome),
		httpClient:   httpClient,
		stat:         statFn,
		mkdirAll:     mkdirAllFn,
		lookPathFn:   opts.LookPath,
	}
}

// EffectivePath returns the effective PATH with ~/.local/bin and mise shims prepended.
func (b *Bootstrapper) EffectivePath() string {
	return b.effectivePth
}

// EffectiveEnv returns a copy of the child environment containing the effective PATH.
func (b *Bootstrapper) EffectiveEnv() []string {
	out := make([]string, len(b.effectiveEnv))
	copy(out, b.effectiveEnv)
	return out
}

// ExistingTools resolves each tool independently without installing anything
// or invoking a Git shim in the caller's workspace. Missing paths are empty.
func (b *Bootstrapper) ExistingTools(ctx context.Context) BaseTools {
	gitPath, _ := b.findExistingGit(ctx, false)
	misePath, _ := b.lookPath("mise")
	return BaseTools{GitPath: gitPath, MisePath: misePath, EffectivePath: b.effectivePth}
}

// EnsureBaseTools ensures functional mise and git executables are available on effective PATH.
func (b *Bootstrapper) EnsureBaseTools(ctx context.Context) (BaseTools, error) {
	misePath, miseInstalled, err := b.ensureMise(ctx)
	if err != nil {
		return BaseTools{}, err
	}

	gitPath, gitInstalled, err := b.ensureGit(ctx, misePath)
	if err != nil {
		return BaseTools{}, err
	}

	return BaseTools{
		MisePath:      misePath,
		GitPath:       gitPath,
		MiseInstalled: miseInstalled,
		GitInstalled:  gitInstalled,
		EffectivePath: b.effectivePth,
	}, nil
}

func (b *Bootstrapper) ensureMise(ctx context.Context) (string, bool, error) {
	if path, err := b.lookPath("mise"); err == nil && path != "" {
		if b.verifyToolVersion(ctx, path) {
			b.verbosef("reusing existing mise at %s", path)
			return path, false, nil
		}
		b.verbosef("mise at %s failed version check; reinstalling", path)
	}

	path, err := b.installMise(ctx)
	if err != nil {
		return "", false, err
	}
	return path, true, nil
}

func (b *Bootstrapper) installMise(ctx context.Context) (string, error) {
	if b.homeDir == "" {
		return "", errors.New("cannot install mise: HOME directory is not set")
	}

	installURL := DefaultMiseInstallURL
	if override, ok := execx.EnvValue(b.effectiveEnv, EnvMiseInstallURL); ok && strings.TrimSpace(override) != "" {
		installURL = strings.TrimSpace(override)
	}
	if err := validateInstallerURL(installURL); err != nil {
		return "", err
	}

	b.verbosef("downloading mise installer from %s", installURL)
	script, err := b.downloadScript(ctx, installURL)
	if err != nil {
		return "", err
	}

	installPath := filepath.Join(b.homeDir, ".local", "bin", "mise")
	if err := b.mkdirAll(filepath.Dir(installPath), 0o755); err != nil {
		return "", fmt.Errorf("create mise install directory: %w", err)
	}

	b.verbosef("installing mise to %s", installPath)
	res, err := b.runner.Run(ctx, execx.Spec{
		Name:  "sh",
		Stdin: bytes.NewReader(script),
		Env:   execx.MergeEnv(b.effectiveEnv, "MISE_INSTALL_PATH="+installPath),
	})
	if err != nil {
		return "", formatCmdError("install mise", res, err)
	}

	resolved, err := b.lookPath("mise")
	if err != nil || resolved == "" {
		if b.isExecutableFile(installPath) {
			resolved = installPath
		} else {
			return "", fmt.Errorf("mise installer completed but mise was not found on PATH or at %s", installPath)
		}
	}

	res, err = b.runner.Run(ctx, execx.Spec{
		Name: resolved,
		Args: []string{"--version"},
		Env:  b.EffectiveEnv(),
	})
	if err != nil {
		return "", formatCmdError("verify installed mise", res, err)
	}

	b.verbosef("installed mise at %s (%s)", resolved, strings.TrimSpace(res.Stdout))
	return resolved, nil
}

func (b *Bootstrapper) ensureGit(ctx context.Context, misePath string) (string, bool, error) {
	if gitPath, ok := b.findExistingGit(ctx, true); ok {
		b.verbosef("reusing existing git at %s", gitPath)
		return gitPath, false, nil
	}
	if b.isLinuxARM64() {
		return "", false, ErrDistroGitRequired
	}

	b.verbosef("installing portable git via mise (%s)", GitDistBackend)
	res, err := b.runner.Run(ctx, execx.Spec{
		Name: misePath,
		Args: []string{"use", "-g", GitDistBackend},
		Dir:  b.homeDir,
		Env:  b.EffectiveEnv(),
	})
	if err != nil {
		return "", false, formatCmdError("install git via mise", res, err)
	}

	gitPath, err := b.resolveInstalledGit(ctx, misePath)
	if err != nil {
		return "", false, err
	}

	res, err = b.runner.Run(ctx, execx.Spec{
		Name: gitPath,
		Args: []string{"--version"},
		Env:  b.EffectiveEnv(),
	})
	if err != nil {
		return "", false, formatCmdError("verify installed git", res, err)
	}

	b.verbosef("installed portable git at %s (%s)", gitPath, strings.TrimSpace(res.Stdout))
	return gitPath, true, nil
}

// findExistingGit resolves Git without entering the workspace through a mise shim
// or invoking the macOS /usr/bin/git stub.
func (b *Bootstrapper) findExistingGit(ctx context.Context, verifyVersion bool) (string, bool) {
	gitPath, err := b.lookPath("git")
	if err != nil || gitPath == "" {
		return "", false
	}

	if b.isMiseGitShim(gitPath) {
		misePath, err := b.lookPath("mise")
		if err == nil {
			gitPath, err = b.resolveMiseGit(ctx, misePath)
			if err != nil {
				b.verbosef("could not resolve Git behind mise shim: %v", err)
			}
		}
		if err != nil {
			if !b.isLinuxARM64() {
				return "", false
			}
			// An unresolved shim can shadow Git installed by the distro after a failed setup.
			dirs := slices.DeleteFunc(filepath.SplitList(b.effectivePth), func(dir string) bool {
				return dir == b.miseShimsDir
			})
			gitPath, err = b.lookPathIn("git", strings.Join(dirs, string(os.PathListSeparator)))
			if err != nil || gitPath == "" || b.isMiseGitShim(gitPath) {
				return "", false
			}
		}
	} else if b.isDarwinGitStub(ctx, gitPath) {
		return "", false
	}

	if verifyVersion && !b.verifyToolVersion(ctx, gitPath) {
		b.verbosef("git at %s failed version check", gitPath)
		return "", false
	}

	return gitPath, true
}

// isDarwinGitStub returns true when running on macOS and gitPath is /usr/bin/git without
// verified Xcode Command Line Tools. It never invokes /usr/bin/git.
func (b *Bootstrapper) isDarwinGitStub(ctx context.Context, gitPath string) bool {
	if b.goos != "darwin" || filepath.Clean(gitPath) != darwinSystemGitPath {
		return false
	}

	res, err := b.runner.Run(ctx, execx.Spec{
		Name: "xcode-select",
		Args: []string{"-p"},
		Env:  b.EffectiveEnv(),
	})
	if err != nil || res.ExitCode != 0 {
		b.verbosef("macOS /usr/bin/git stub detected (xcode-select -p failed); skipping invocation")
		return true
	}

	devDir := strings.TrimSpace(res.Stdout)
	if devDir == "" {
		b.verbosef("macOS /usr/bin/git stub detected (xcode-select -p returned empty path); skipping invocation")
		return true
	}

	realGit := filepath.Join(devDir, "usr", "bin", "git")
	if !b.isExecutableFile(realGit) {
		b.verbosef("macOS /usr/bin/git stub detected (%s missing or not executable); skipping invocation", realGit)
		return true
	}

	return false
}

func (b *Bootstrapper) resolveInstalledGit(ctx context.Context, misePath string) (string, error) {
	if gitPath, err := b.lookPath("git"); err == nil && gitPath != "" &&
		!b.isDarwinSystemGit(gitPath) && !b.isMiseGitShim(gitPath) {
		return gitPath, nil
	}
	return b.resolveMiseGit(ctx, misePath)
}

// Resolve from HOME so workspace Git operations can run before mise.toml is trusted.
func (b *Bootstrapper) resolveMiseGit(ctx context.Context, misePath string) (string, error) {
	gitPath, err := b.miseWhich(ctx, misePath, "git")
	if err != nil {
		return "", fmt.Errorf("resolve installed git: %w", err)
	}
	if b.isDarwinGitStub(ctx, gitPath) {
		return "", errors.New("resolved git is macOS /usr/bin/git stub after installing portable git")
	}
	if b.isMiseGitShim(gitPath) {
		return "", errors.New("mise did not resolve Git to a direct executable")
	}
	return gitPath, nil
}

func (b *Bootstrapper) isMiseGitShim(path string) bool {
	return b.miseShimsDir != "" && filepath.Clean(path) == filepath.Join(b.miseShimsDir, "git")
}

func (b *Bootstrapper) isLinuxARM64() bool {
	return b.goos == "linux" && b.goarch == "arm64"
}

func (b *Bootstrapper) isDarwinSystemGit(path string) bool {
	return b.goos == "darwin" && filepath.Clean(path) == darwinSystemGitPath
}

func (b *Bootstrapper) miseWhich(ctx context.Context, misePath, tool string) (string, error) {
	res, err := b.runner.Run(ctx, execx.Spec{
		Name: misePath,
		Args: []string{"which", tool},
		Dir:  b.homeDir,
		Env:  b.EffectiveEnv(),
	})
	if err != nil {
		return "", formatCmdError("mise which "+tool, res, err)
	}
	resolved := strings.TrimSpace(res.Stdout)
	if resolved == "" {
		return "", fmt.Errorf("mise which %s returned empty path", tool)
	}
	return resolved, nil
}

func (b *Bootstrapper) verifyToolVersion(ctx context.Context, toolPath string) bool {
	// A PATH entry can be a script. Probe it with no user credentials.
	env := slices.DeleteFunc(b.EffectiveEnv(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return !execx.ToolVariable(name)
	})
	res, err := b.runner.Run(ctx, execx.Spec{
		Name: toolPath,
		Args: []string{"--version"},
		Env:  env,
	})
	return err == nil && res.ExitCode == 0
}

func (b *Bootstrapper) lookPath(file string) (string, error) {
	_, isOS := b.runner.(*execx.OSRunner)
	if b.lookPathFn != nil || isOS {
		return b.lookPathIn(file, b.effectivePth)
	}
	return b.runner.LookPath(file)
}

func (b *Bootstrapper) lookPathIn(file, path string) (string, error) {
	if b.lookPathFn != nil {
		return b.lookPathFn(file, path)
	}
	return execx.LookPathIn(file, path)
}

func (b *Bootstrapper) isExecutableFile(path string) bool {
	info, err := b.stat(path)
	if err != nil {
		return false
	}
	if info.IsDir() {
		return false
	}
	return info.Mode()&0o111 != 0
}

func (b *Bootstrapper) downloadScript(ctx context.Context, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build mise installer request: %w", err)
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download mise installer: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("download mise installer: unexpected HTTP status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxInstallerScriptBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read mise installer response: %w", err)
	}
	if len(body) > maxInstallerScriptBytes {
		return nil, errors.New("mise installer script exceeds maximum allowed size")
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, errors.New("mise installer response was empty")
	}
	return body, nil
}

func (b *Bootstrapper) verbosef(format string, args ...any) {
	if b.printer != nil {
		b.printer.Verbosef(format, args...)
	}
}

func validateInstallerURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid mise installer URL: %w", err)
	}
	if u.Host == "" {
		return fmt.Errorf("invalid mise installer URL %q: missing host", rawURL)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if isLoopbackHost(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("invalid mise installer URL %q: https is required for non-local hosts", rawURL)
	default:
		return fmt.Errorf("invalid mise installer URL %q: unsupported scheme %q", rawURL, u.Scheme)
	}
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func formatCmdError(action string, res execx.Result, err error) error {
	detail := strings.TrimSpace(res.Stderr)
	if detail == "" {
		detail = strings.TrimSpace(res.Stdout)
	}
	detail = output.Redact(detail)
	if detail != "" {
		return fmt.Errorf("%s: %s: %w", action, detail, err)
	}
	return fmt.Errorf("%s: %w", action, err)
}
