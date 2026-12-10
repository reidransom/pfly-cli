package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/reidransom/pfly-cli/internal/bootstrap"
	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

const (
	credentialHelperBinary = "git-credential-r2ware"
	envNoBrowser           = "R2WARE_GIT_NO_BROWSER"
)

// Bootstrapper is the narrow bootstrap dependency used by Manager during login.
type Bootstrapper interface {
	EnsureBaseTools(ctx context.Context) (bootstrap.BaseTools, error)
	EnsureR2wareAuthHelper(ctx context.Context, origin string) (bootstrap.AuthHelperResult, error)
	EffectiveEnv() []string
}

// Options configures a Manager with injectable runner, bootstrapper, store, and OS hooks.
type Options struct {
	Runner       execx.Runner
	Printer      *output.Printer
	Bootstrapper Bootstrapper
	Store        *Store
	GOOS         string
	Env          []string
	HomeDir      string
	LookPath     func(file, pathEnv string) (string, error)
	Now          func() time.Time
}

// LoginOptions specifies parameters for a login operation.
type LoginOptions struct {
	Origin    string
	Headless  bool
	NoBrowser bool
	Name      string
	Email     string
}

// LoginResult reports the non-secret outcome of Login.
type LoginResult struct {
	Origin              string
	Name                string
	Email               string
	Scope               string
	Headless            bool
	WhoamiSupported     bool
	GitAuthorConfigured bool
	GitUserName         string
	GitUserEmail        string
	ToolsInstalled      bool
	AuthStorePath       string
}

// LogoutResult reports the outcome of Logout.
type LogoutResult struct {
	Origin        string
	HelperInvoked bool
	AccountFound  bool
	AuthStorePath string
}

// Manager orchestrates authentication, identity lookup, Git authorship setup,
// and non-secret XDG auth metadata persistence.
type Manager struct {
	runner       execx.Runner
	printer      *output.Printer
	bootstrapper Bootstrapper
	store        *Store
	goos         string
	baseEnv      []string
	homeDir      string
	lookPathFn   func(file, pathEnv string) (string, error)
	now          func() time.Time
}

// New constructs a Manager with sensible defaults for any omitted Options fields.
func New(opts Options) *Manager {
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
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

	bs := opts.Bootstrapper
	if bs == nil {
		bs = bootstrap.New(bootstrap.Options{
			Runner:   opts.Runner,
			Printer:  opts.Printer,
			GOOS:     goos,
			Env:      baseEnv,
			HomeDir:  homeDir,
			LookPath: opts.LookPath,
		})
	}

	runner := opts.Runner
	if runner == nil {
		runner = execx.NewOSRunner(bs.EffectiveEnv())
	}

	store := opts.Store
	if store == nil {
		xdgStateHome, _ := execx.EnvValue(baseEnv, "XDG_STATE_HOME")
		if path, err := StorePath(homeDir, xdgStateHome); err == nil {
			store = NewStore(path)
		}
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &Manager{
		runner:       runner,
		printer:      opts.Printer,
		bootstrapper: bs,
		store:        store,
		goos:         goos,
		baseEnv:      baseEnv,
		homeDir:      homeDir,
		lookPathFn:   opts.LookPath,
		now:          nowFn,
	}
}

// ShouldDisableBrowser reports whether interactive browser opening should be disabled
// based on explicit flags, R2WARE_GIT_NO_BROWSER=1, or a headless Linux environment.
func ShouldDisableBrowser(goos string, env []string, headlessFlag, noBrowserFlag bool) bool {
	if headlessFlag || noBrowserFlag {
		return true
	}
	if val, ok := execx.EnvValue(env, envNoBrowser); ok && strings.TrimSpace(val) == "1" {
		return true
	}
	if goos == "linux" {
		display, _ := execx.EnvValue(env, "DISPLAY")
		wayland, _ := execx.EnvValue(env, "WAYLAND_DISPLAY")
		if strings.TrimSpace(display) == "" && strings.TrimSpace(wayland) == "" {
			return true
		}
	}
	return false
}

// Login bootstraps required tools and the r2ware credential helper, authenticates with origin,
// fetches identity and session scope, configures global Git authorship safely, and persists
// non-secret account metadata to auth.json.
func (m *Manager) Login(ctx context.Context, opts LoginOptions) (LoginResult, error) {
	origin, scheme, host, err := ParseOriginParts(opts.Origin)
	if err != nil {
		return LoginResult{}, err
	}

	if m.store == nil {
		return LoginResult{}, errors.New("auth store is not configured")
	}

	m.verbosef("starting login for %s", origin)

	baseTools, err := m.bootstrapper.EnsureBaseTools(ctx)
	if err != nil {
		return LoginResult{}, fmt.Errorf("prepare required tools: %w", err)
	}

	helperRes, err := m.bootstrapper.EnsureR2wareAuthHelper(ctx, origin)
	if err != nil {
		return LoginResult{}, fmt.Errorf("prepare authentication helper: %w", err)
	}

	helperPath := helperRes.HelperPath
	if helperPath == "" {
		helperPath = credentialHelperBinary
	}
	gitPath := baseTools.GitPath
	if gitPath == "" {
		gitPath = "git"
	}

	effEnv := m.effectiveEnv()
	noBrowser := ShouldDisableBrowser(m.goos, effEnv, opts.Headless, opts.NoBrowser)
	m.verbosef("invoking %s get for %s (headless=%v)", helperPath, origin, noBrowser)

	if err := m.runCredentialGet(ctx, helperPath, scheme, host, effEnv, noBrowser); err != nil {
		return LoginResult{}, err
	}

	whoami, whoamiOK := m.queryWhoami(ctx, helperPath, origin, effEnv)

	existingName, err := m.readGlobalGitConfig(ctx, gitPath, "user.name", effEnv)
	if err != nil {
		return LoginResult{}, err
	}
	existingEmail, err := m.readGlobalGitConfig(ctx, gitPath, "user.email", effEnv)
	if err != nil {
		return LoginResult{}, err
	}

	flagName := strings.TrimSpace(opts.Name)
	flagEmail := strings.TrimSpace(opts.Email)

	finalGitName := existingName
	finalGitEmail := existingEmail
	var gitConfigured bool

	if targetName, shouldSet := resolveGitAuthorField(flagName, existingName, whoami.Name); shouldSet {
		if err := m.writeGlobalGitConfig(ctx, gitPath, "user.name", targetName, effEnv); err != nil {
			return LoginResult{}, err
		}
		finalGitName = targetName
		gitConfigured = true
		m.verbosef("configured global git user.name")
	} else if existingName != "" && whoami.Name != "" && existingName != whoami.Name {
		m.verbosef("preserving existing global git user.name")
	}

	if targetEmail, shouldSet := resolveGitAuthorField(flagEmail, existingEmail, whoami.Email); shouldSet {
		if err := m.writeGlobalGitConfig(ctx, gitPath, "user.email", targetEmail, effEnv); err != nil {
			return LoginResult{}, err
		}
		finalGitEmail = targetEmail
		gitConfigured = true
		m.verbosef("configured global git user.email")
	} else if existingEmail != "" && whoami.Email != "" && existingEmail != whoami.Email {
		m.verbosef("preserving existing global git user.email")
	}

	accountName := firstNonEmpty(flagName, whoami.Name, finalGitName)
	accountEmail := firstNonEmpty(flagEmail, whoami.Email, finalGitEmail)
	scope := ScopeUnknown
	if whoamiOK {
		scope = normalizeScope(whoami.Scope)
	}

	acct := Account{
		Name:      accountName,
		Email:     accountEmail,
		Scope:     scope,
		UpdatedAt: m.now().UTC().Truncate(time.Second),
	}
	if err := m.store.Upsert(origin, acct); err != nil {
		return LoginResult{}, fmt.Errorf("save account metadata: %w", err)
	}
	m.verbosef("saved non-secret account metadata for %s (scope=%s) to %s", origin, scope, m.store.Path)

	return LoginResult{
		Origin:              origin,
		Name:                accountName,
		Email:               accountEmail,
		Scope:               scope,
		Headless:            noBrowser,
		WhoamiSupported:     whoamiOK,
		GitAuthorConfigured: gitConfigured,
		GitUserName:         finalGitName,
		GitUserEmail:        finalGitEmail,
		ToolsInstalled:      baseTools.MiseInstalled || baseTools.GitInstalled || helperRes.HelperInstalled,
		AuthStorePath:       m.store.Path,
	}, nil
}

// Logout signs out of origin via git-credential-r2ware when installed and removes
// origin from auth.json. It succeeds idempotently when already signed out.
func (m *Manager) Logout(ctx context.Context, rawOrigin string) (LogoutResult, error) {
	origin, err := NormalizeOrigin(rawOrigin)
	if err != nil {
		return LogoutResult{}, err
	}

	if m.store == nil {
		return LogoutResult{}, errors.New("auth store is not configured")
	}

	effEnv := m.effectiveEnv()
	var helperInvoked bool

	if helperPath, err := m.lookPath(credentialHelperBinary, effEnv); err == nil && helperPath != "" {
		m.verbosef("invoking %s sign-out %s", helperPath, origin)
		res, runErr := m.runner.Run(ctx, execx.Spec{
			Name: helperPath,
			Args: []string{"sign-out", origin},
			Env:  effEnv,
		})
		if runErr != nil {
			detail := strings.TrimSpace(res.Stderr)
			if detail == "" {
				detail = strings.TrimSpace(res.Stdout)
			}
			detail = output.Redact(detail)
			if detail != "" {
				return LogoutResult{}, fmt.Errorf("sign out of %s: %s: %w", origin, detail, runErr)
			}
			return LogoutResult{}, fmt.Errorf("sign out of %s: %w", origin, runErr)
		}
		helperInvoked = true
	} else {
		m.verbosef("%s not found on PATH; skipping helper sign-out", credentialHelperBinary)
	}

	removed, err := m.store.Remove(origin)
	if err != nil {
		return LogoutResult{}, fmt.Errorf("remove account metadata: %w", err)
	}
	if removed {
		m.verbosef("removed %s from %s", origin, m.store.Path)
	} else {
		m.verbosef("%s was not present in %s (already signed out)", origin, m.store.Path)
	}

	return LogoutResult{
		Origin:        origin,
		HelperInvoked: helperInvoked,
		AccountFound:  removed,
		AuthStorePath: m.store.Path,
	}, nil
}

func (m *Manager) runCredentialGet(ctx context.Context, helperPath, scheme, host string, effEnv []string, noBrowser bool) error {
	stdinPayload := fmt.Sprintf("protocol=%s\nhost=%s\n\n", scheme, host)

	runEnv := effEnv
	if noBrowser {
		runEnv = execx.MergeEnv(effEnv, envNoBrowser+"=1")
	}

	var noticeWriter *noticeLineWriter
	spec := execx.Spec{
		Name:  helperPath,
		Args:  []string{"get"},
		Env:   runEnv,
		Stdin: strings.NewReader(stdinPayload),
	}
	if m.printer != nil {
		noticeWriter = newNoticeLineWriter(m.printer)
		spec.StderrWriter = noticeWriter
	}

	res, err := m.runner.Run(ctx, spec)
	// Discard stdout immediately so returned password= values are never logged, returned, or retained.
	res.Stdout = ""

	if noticeWriter != nil {
		noticeWriter.Flush()
		// Fallback for stub runners that populate Result.Stderr without streaming to Spec.StderrWriter.
		if err == nil && !noticeWriter.WroteAny() && strings.TrimSpace(res.Stderr) != "" {
			for _, line := range splitLines(res.Stderr) {
				m.printer.Notice(line)
			}
		}
	}

	if err != nil {
		detail := output.Redact(strings.TrimSpace(res.Stderr))
		if detail != "" {
			return fmt.Errorf("authenticate with %s://%s: %s: %w", scheme, host, detail, err)
		}
		return fmt.Errorf("authenticate with %s://%s: %w", scheme, host, err)
	}

	return nil
}

type whoamiPayload struct {
	Origin string `json:"origin"`
	Name   string `json:"name"`
	Email  string `json:"email"`
	Scope  string `json:"scope"`
}

func (m *Manager) queryWhoami(ctx context.Context, helperPath, origin string, effEnv []string) (whoamiPayload, bool) {
	res, err := m.runner.Run(ctx, execx.Spec{
		Name: helperPath,
		Args: []string{"whoami", "--json", origin},
		Env:  effEnv,
	})
	if err != nil {
		detail := output.Redact(strings.TrimSpace(res.Stderr))
		if detail == "" {
			detail = output.Redact(strings.TrimSpace(res.Stdout))
		}
		m.verbosef("%s whoami not supported or failed (%v: %s); falling back to local identity", credentialHelperBinary, err, detail)
		return whoamiPayload{}, false
	}

	trimmed := strings.TrimSpace(res.Stdout)
	if trimmed == "" || !strings.HasPrefix(trimmed, "{") || !strings.HasSuffix(trimmed, "}") {
		m.verbosef("%s whoami returned non-JSON output; falling back to local identity", credentialHelperBinary)
		return whoamiPayload{}, false
	}

	var payload whoamiPayload
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		m.verbosef("%s whoami returned invalid JSON (%v); falling back to local identity", credentialHelperBinary, err)
		return whoamiPayload{}, false
	}

	payload.Origin = strings.TrimSpace(payload.Origin)
	payload.Name = strings.TrimSpace(payload.Name)
	payload.Email = strings.TrimSpace(payload.Email)
	payload.Scope = normalizeScope(payload.Scope)

	m.verbosef("retrieved account identity via whoami (scope=%s)", payload.Scope)
	return payload, true
}

func (m *Manager) readGlobalGitConfig(ctx context.Context, gitPath, key string, effEnv []string) (string, error) {
	res, err := m.runner.Run(ctx, execx.Spec{
		Name: gitPath,
		Args: []string{"config", "--global", "--get", key},
		Env:  effEnv,
	})
	if err != nil {
		if res.ExitCode == 1 {
			return "", nil
		}
		detail := output.Redact(strings.TrimSpace(res.Stderr))
		if detail != "" {
			return "", fmt.Errorf("read git %s: %s: %w", key, detail, err)
		}
		return "", fmt.Errorf("read git %s: %w", key, err)
	}
	return strings.TrimSpace(res.Stdout), nil
}

func (m *Manager) writeGlobalGitConfig(ctx context.Context, gitPath, key, value string, effEnv []string) error {
	res, err := m.runner.Run(ctx, execx.Spec{
		Name: gitPath,
		Args: []string{"config", "--global", key, value},
		Env:  effEnv,
	})
	if err != nil {
		detail := output.Redact(strings.TrimSpace(res.Stderr))
		if detail != "" {
			return fmt.Errorf("set git %s: %s: %w", key, detail, err)
		}
		return fmt.Errorf("set git %s: %w", key, err)
	}
	return nil
}

func (m *Manager) effectiveEnv() []string {
	if m.bootstrapper != nil {
		if env := m.bootstrapper.EffectiveEnv(); len(env) > 0 {
			return env
		}
	}
	out := make([]string, len(m.baseEnv))
	copy(out, m.baseEnv)
	return out
}

func (m *Manager) lookPath(file string, effEnv []string) (string, error) {
	pathEnv, _ := execx.EnvValue(effEnv, "PATH")
	if m.lookPathFn != nil {
		return m.lookPathFn(file, pathEnv)
	}
	if _, isOS := m.runner.(*execx.OSRunner); isOS {
		return execx.LookPathIn(file, pathEnv)
	}
	return m.runner.LookPath(file)
}

func (m *Manager) verbosef(format string, args ...any) {
	if m.printer != nil {
		m.printer.Verbosef(format, args...)
	}
}

func resolveGitAuthorField(flagVal, existingVal, whoamiVal string) (string, bool) {
	if flagVal != "" {
		return flagVal, true
	}
	if existingVal == "" && whoamiVal != "" {
		return whoamiVal, true
	}
	return "", false
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func splitLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// noticeLineWriter streams complete lines from a subprocess stderr directly to Printer.Notice
// (which redacts secrets and writes to stderr) so headless device prompts appear immediately.
type noticeLineWriter struct {
	mu       sync.Mutex
	printer  *output.Printer
	buf      bytes.Buffer
	wroteAny bool
}

func newNoticeLineWriter(printer *output.Printer) *noticeLineWriter {
	return &noticeLineWriter{printer: printer}
}

func (w *noticeLineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if len(p) == 0 {
		return 0, nil
	}
	w.wroteAny = true
	_, _ = w.buf.Write(p)

	for {
		data := w.buf.Bytes()
		idx := bytes.IndexByte(data, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimSuffix(string(data[:idx]), "\r")
		w.buf.Next(idx + 1)
		w.printer.Notice(line)
	}
	return len(p), nil
}

func (w *noticeLineWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.buf.Len() == 0 {
		return
	}
	line := strings.TrimSuffix(w.buf.String(), "\r")
	w.buf.Reset()
	w.printer.Notice(line)
}

func (w *noticeLineWriter) WroteAny() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.wroteAny
}
