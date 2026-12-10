package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/reidransom/pfly-cli/internal/auth"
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
	Stdin       io.Reader
	Stdout      io.Writer
	Stderr      io.Writer
	Getenv      func(string) string
	Environ     func() []string
	GOOS        string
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

// NewRootCommand constructs the root pfly Cobra command with persistent flags.
func NewRootCommand(app *App) *cobra.Command {
	if app == nil {
		app = NewApp()
	}
	app.ensureDefaults()

	cmd := &cobra.Command{
		Use:           "pfly",
		Short:         "Manage your website workspace and Local Preview",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRun: func(_ *cobra.Command, _ []string) {
			app.InitPrinter()
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}

	pf := cmd.PersistentFlags()
	pf.BoolVar(&app.Flags.JSON, "json", false, "Output structured JSON to stdout")
	pf.BoolVarP(&app.Flags.Verbose, "verbose", "v", false, "Emit redacted diagnostic details to stderr")
	pf.BoolVar(&app.Flags.NoBrowser, "no-browser", false, "Do not open a browser automatically")

	cmd.AddCommand(
		newLoginCommand(app),
		newLogoutCommand(app),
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
	if errors.As(err, &cliErr) {
		code := cliErr.Code
		if code == "" {
			code = "cli_error"
		}
		msg := cliErr.Message
		if msg == "" {
			msg = cliErr.Error()
		}
		_ = printer.Error(cmdName, code, msg, cliErr.Details)
		return cliErr.EffectiveExitCode()
	}

	_ = printer.Error(cmdName, "cli_error", err.Error(), "")
	return 1
}

// Main is the process entrypoint used by cmd/pfly.
func Main(args []string) int {
	app := NewApp()
	root := NewRootCommand(app)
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
