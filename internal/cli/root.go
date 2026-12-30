package cli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/bootstrap"
	"github.com/reidransom/pfly-cli/internal/browser"
	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

// AuthService handles account login and logout operations.
type AuthService interface {
	Login(ctx context.Context, opts auth.LoginOptions) (auth.LoginResult, error)
	Logout(ctx context.Context, origin string) (auth.LogoutResult, error)
}

// GlobalFlags holds persistent CLI flags shared across all pfly commands.
type GlobalFlags struct {
	JSON      bool
	Verbose   bool
	NoBrowser bool
}

// App bundles shared CLI state, I/O streams, and dependencies for commands.
type App struct {
	Flags       GlobalFlags
	Printer     *output.Printer
	Runner      execx.Runner
	AuthService AuthService
	Browser     browser.Opener
	Stdin       io.Reader
	Stdout      io.Writer
	Stderr      io.Writer
	Getenv      func(string) string
	Environ     func() []string
	Getwd       func() (string, error)
	GOOS        string
	GOARCH      string

	hostingTransport http.RoundTripper
	readiness        previewReadiness
}

// NewApp constructs an App configured with standard OS streams and dependencies.
func NewApp() *App {
	app := &App{
		Runner: execx.NewOSRunner(nil),
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Getenv: os.Getenv,
	}
	app.InitPrinter()
	return app
}

func (a *App) ensureDefaults() {
	if a.Stdin == nil {
		a.Stdin = os.Stdin
	}
	if a.Stdout == nil {
		a.Stdout = os.Stdout
	}
	if a.Stderr == nil {
		a.Stderr = os.Stderr
	}
	if a.Getenv == nil {
		a.Getenv = os.Getenv
	}
	if a.Runner == nil {
		a.Runner = execx.NewOSRunner(nil)
	}
}

// InitPrinter initializes or refreshes App.Printer from the current flags and writers.
func (a *App) InitPrinter() {
	a.ensureDefaults()
	a.Printer = output.New(output.Options{
		Stdout:  a.Stdout,
		Stderr:  a.Stderr,
		JSON:    a.Flags.JSON,
		Verbose: a.Flags.Verbose,
	})
}

// NoBrowser reports whether automatic browser opening is disabled via --no-browser
// or R2WARE_GIT_NO_BROWSER=1.
func (a *App) NoBrowser() bool {
	a.ensureDefaults()
	if a.Flags.NoBrowser {
		return true
	}
	return strings.TrimSpace(a.Getenv("R2WARE_GIT_NO_BROWSER")) == "1"
}

func (a *App) baseEnv() []string {
	var env []string
	if a.Environ != nil {
		env = a.Environ()
	} else if osRunner, ok := a.Runner.(*execx.OSRunner); ok && osRunner != nil && osRunner.BaseEnv != nil {
		env = osRunner.BaseEnv
	} else {
		env = os.Environ()
	}
	// Only a freshly confirmed publication may supply these values.
	return slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "R2WARE_PUBLISH_INTENT", "PFLY_GIT_HEADER", "PFLY_API_TOKEN", "PFLY_GRANT_ID",
			"PFLY_TARGET_URL", "PFLY_UPLOAD_ID", "PFLY_API_ORIGIN", "PFLY_SITE", "PFLY_CDN_URL",
			"PFLY_BRANCH", "PFLY_REVISION", "PFLY_ENVIRONMENT", "PFLY_REPOSITORY":
			return true
		}
		return false
	})
}

func (a *App) newBootstrapper() *bootstrap.Bootstrapper {
	return bootstrap.New(bootstrap.Options{
		Runner:  a.Runner,
		Printer: a.Printer,
		GOOS:    a.GOOS,
		GOARCH:  a.GOARCH,
		Env:     a.baseEnv(),
	})
}

func (a *App) browserOpener(env []string) browser.Opener {
	if a.Browser != nil {
		return a.Browser
	}
	return browser.New(browser.Options{
		Runner:    a.Runner,
		Printer:   a.Printer,
		GOOS:      a.GOOS,
		Env:       env,
		Getenv:    a.Getenv,
		NoBrowser: a.NoBrowser(),
		JSON:      a.Printer.IsJSON(),
	})
}

func (a *App) workingDir() (string, error) {
	if a.Getwd != nil {
		return a.Getwd()
	}
	return os.Getwd()
}

func (a *App) resolveDir(dir string) (string, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		wd, err := a.workingDir()
		if err != nil {
			return "", err
		}
		return filepath.Clean(wd), nil
	}
	if filepath.IsAbs(trimmed) {
		return filepath.Clean(trimmed), nil
	}
	wd, err := a.workingDir()
	if err != nil {
		return filepath.Abs(trimmed)
	}
	return filepath.Clean(filepath.Join(wd, trimmed)), nil
}

// NewRootCommand constructs the root pfly Cobra command with persistent flags.
func NewRootCommand(app *App) *cobra.Command {
	if app == nil {
		app = NewApp()
	}
	app.ensureDefaults()

	cmd := &cobra.Command{
		Use:           "pfly",
		Short:         "Preview, share, or publish the website checked out with Git",
		Version:       ResolvedVersion(),
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRun: func(_ *cobra.Command, _ []string) {
			app.InitPrinter()
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}

	// Register --version without -v so -v stays reserved for --verbose.
	cmd.Flags().Bool("version", false, "Print version for pfly")

	pf := cmd.PersistentFlags()
	pf.BoolVar(&app.Flags.JSON, "json", false, "Output structured JSON to stdout")
	pf.BoolVarP(&app.Flags.Verbose, "verbose", "v", false, "Emit redacted diagnostic details to stderr")
	pf.BoolVar(&app.Flags.NoBrowser, "no-browser", false, "Do not open a browser automatically")

	cmd.AddCommand(
		newLoginCommand(app),
		newLogoutCommand(app),
		newInitCommand(app),
		newOpenCommand(app),
		newPreviewCommand(app),
		newStatusCommand(app),
		newSyncCommand(app),
		newShareCommand(app),
		newPublishCommand(app),
		newDoctorCommand(app),
	)

	return cmd
}

// ExecuteCommand runs root with args and returns the process exit code, rendering
// any error cleanly via App.Printer in human or --json mode.
func ExecuteCommand(root *cobra.Command, app *App, args []string) int {
	if app == nil {
		app = NewApp()
	}
	app.ensureDefaults()

	root.SetArgs(args)
	root.SetIn(app.Stdin)
	root.SetOut(app.Stdout)
	root.SetErr(app.Stderr)

	executedCmd, err := root.ExecuteC()
	if err == nil {
		return 0
	}

	jsonMode := app.Flags.JSON || argsEnableBoolFlag(args, "--json")
	verboseMode := app.Flags.Verbose || argsEnableBoolFlag(args, "--verbose") || argsEnableBoolFlag(args, "-v")
	printer := output.New(output.Options{
		Stdout:  app.Stdout,
		Stderr:  app.Stderr,
		JSON:    jsonMode,
		Verbose: verboseMode,
	})

	cmdName := root.Name()
	if executedCmd != nil && executedCmd.Name() != "" {
		cmdName = executedCmd.Name()
	}

	var cliErr *CLIError
	if errors.Is(err, bootstrap.ErrDistroGitRequired) {
		cliErr = NewError("git_missing", "Git is missing or unusable on Linux arm64. Install the git package with your distribution's package manager, then retry the same pFly command.")
		err = cliErr
	} else if !errors.As(err, &cliErr) {
		cliErr = NewError("cli_error", err.Error())
	}
	if cliErr.Silent {
		return cliErr.EffectiveExitCode()
	}

	code := cliErr.Code
	if code == "" {
		code = "cli_error"
	}
	if jsonMode {
		_ = printer.Error(cmdName, code, cliErr.Error(), cliErr.Details)
	} else {
		display := presentError(cmdName, err, cliErr, cliErr.recovery, verboseMode)
		_ = printer.Error(cmdName, code, display.message, display.details)
		if display.recovery != "" {
			printer.Notice(display.recovery)
		}
	}
	return cliErr.EffectiveExitCode()
}

// Main is the process entrypoint used by cmd/pfly.
func Main(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	app := NewApp()
	root := NewRootCommand(app)
	root.SetContext(ctx)
	return ExecuteCommand(root, app, args)
}

func argsEnableBoolFlag(args []string, flag string) bool {
	prefix := flag + "="
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == flag {
			return true
		}
		if strings.HasPrefix(arg, prefix) {
			val := strings.ToLower(strings.TrimSpace(arg[len(prefix):]))
			return val == "true" || val == "1"
		}
	}
	return false
}
