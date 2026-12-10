package browser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"runtime"
	"strings"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

// EnvNoBrowser disables automatic browser opening when set to "1".
const EnvNoBrowser = "R2WARE_GIT_NO_BROWSER"

// Opener launches a URL in the host operating system's browser.
type Opener interface {
	Open(ctx context.Context, rawURL string) error
}

// Options configures an OSOpener.
type Options struct {
	Runner    execx.Runner
	Printer   *output.Printer
	GOOS      string
	Env       []string
	Getenv    func(string) string
	Disabled  bool
	NoBrowser bool
	JSON      bool
}

// OSOpener implements Opener using `open` on macOS (darwin) and `xdg-open` on Linux.
type OSOpener struct {
	Runner   execx.Runner
	Printer  *output.Printer
	GOOS     string
	Env      []string
	Getenv   func(string) string
	Disabled bool
}

var _ Opener = (*OSOpener)(nil)

// New constructs an OSOpener with defaults for any omitted Options fields.
func New(opts Options) *OSOpener {
	goos := strings.TrimSpace(opts.GOOS)
	if goos == "" {
		goos = runtime.GOOS
	}

	disabled := opts.Disabled || opts.NoBrowser || opts.JSON
	if opts.Printer != nil && opts.Printer.IsJSON() {
		disabled = true
	}

	return &OSOpener{
		Runner:   opts.Runner,
		Printer:  opts.Printer,
		GOOS:     goos,
		Env:      opts.Env,
		Getenv:   opts.Getenv,
		Disabled: disabled,
	}
}

// ShouldDisable reports whether automatic browser launching should be skipped due to
// --no-browser, --json, or R2WARE_GIT_NO_BROWSER=1.
func ShouldDisable(noBrowser, jsonMode bool, getenv func(string) string) bool {
	if noBrowser || jsonMode {
		return true
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	return strings.TrimSpace(getenv(EnvNoBrowser)) == "1"
}

// IsDisabled reports whether browser launching is currently suppressed via Disabled,
// JSON output mode, or R2WARE_GIT_NO_BROWSER=1.
func (o *OSOpener) IsDisabled() bool {
	if o == nil || o.Disabled {
		return true
	}
	if o.Printer != nil && o.Printer.IsJSON() {
		return true
	}
	return strings.TrimSpace(o.envLookup(EnvNoBrowser)) == "1"
}

// Open launches rawURL in the host system browser unless disabled.
func (o *OSOpener) Open(ctx context.Context, rawURL string) error {
	if o.IsDisabled() {
		o.verbosef("skipping browser launch for %s (disabled)", rawURL)
		return nil
	}

	if err := validateBrowserURL(rawURL); err != nil {
		return err
	}

	cmd, err := launcherCommand(o.effectiveGOOS())
	if err != nil {
		return err
	}

	if ctx == nil {
		ctx = context.Background()
	}

	runner := o.Runner
	if runner == nil {
		runner = execx.NewOSRunner(o.Env)
	}

	o.verbosef("opening %s with %s", rawURL, cmd)
	res, err := runner.Run(ctx, execx.Spec{
		Name: cmd,
		Args: []string{rawURL},
		Env:  o.Env,
	})
	if err != nil {
		detail := strings.TrimSpace(res.Stderr)
		if detail == "" {
			detail = strings.TrimSpace(res.Stdout)
		}
		detail = output.Redact(detail)
		if detail != "" {
			return fmt.Errorf("open browser via %s: %s: %w", cmd, detail, err)
		}
		return fmt.Errorf("open browser via %s: %w", cmd, err)
	}

	return nil
}

func (o *OSOpener) effectiveGOOS() string {
	if o != nil && strings.TrimSpace(o.GOOS) != "" {
		return strings.TrimSpace(o.GOOS)
	}
	return runtime.GOOS
}

func (o *OSOpener) envLookup(key string) string {
	if o.Getenv != nil {
		return o.Getenv(key)
	}
	if o.Env != nil {
		val, _ := execx.EnvValue(o.Env, key)
		return val
	}
	return os.Getenv(key)
}

func (o *OSOpener) verbosef(format string, args ...any) {
	if o != nil && o.Printer != nil {
		o.Printer.Verbosef(format, args...)
	}
}

func launcherCommand(goos string) (string, error) {
	switch goos {
	case "darwin":
		return "open", nil
	case "linux":
		return "xdg-open", nil
	default:
		return "", fmt.Errorf("unsupported operating system %q for opening browser", goos)
	}
}

func validateBrowserURL(rawURL string) error {
	if rawURL == "" {
		return errors.New("browser URL is empty")
	}
	if strings.TrimSpace(rawURL) != rawURL || strings.ContainsAny(rawURL, " \t\r\n") {
		return fmt.Errorf("invalid browser URL %q: contains whitespace", rawURL)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid browser URL %q: %w", rawURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("invalid browser URL %q: must use http or https scheme", rawURL)
	}
	if u.Hostname() == "" {
		return fmt.Errorf("invalid browser URL %q: missing host", rawURL)
	}
	return nil
}
