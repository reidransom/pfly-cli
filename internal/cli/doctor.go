package cli

import (
	"context"
	"time"

	"github.com/spf13/cobra"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/doctor"
	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
	"github.com/reidransom/pfly-cli/internal/output"
)

type doctorJSONOutput struct {
	RepoRoot        string              `json:"repo_root,omitempty"`
	LocalPreviewURL string              `json:"local_preview_url,omitempty"`
	Checks          []doctor.Check      `json:"checks"`
	Error           *output.ErrorDetail `json:"error,omitempty"`
}

func newDoctorCommand(app *App) *cobra.Command {
	var (
		dirFlag string
		timeout time.Duration
	)

	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check the current branch on the website remote and verify mise.toml tasks",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()

			if timeout <= 0 {
				return NewError("invalid_timeout", "Timeout must be greater than zero.")
			}

			bs := app.newBootstrapper()
			baseTools, err := bs.EnsureBaseTools(ctx)
			if err != nil {
				return WrapError("bootstrap_failed", "Could not install required tools.", err).
					WithDetails(err.Error())
			}

			effEnv := execx.MergeEnv(bs.EffectiveEnv(), "GIT_TERMINAL_PROMPT=0", "R2WARE_GIT_NO_BROWSER=1")
			targetDir, err := app.resolveDir(dirFlag)
			if err != nil {
				return WrapError("workspace_error", "Could not determine the repository folder.", err).
					WithDetails(err.Error())
			}

			g := gitx.New(gitx.Options{Runner: app.Runner, Printer: app.Printer, GitPath: baseTools.GitPath, Env: effEnv})
			m := misex.New(misex.Options{Runner: app.Runner, Printer: app.Printer, MisePath: baseTools.MisePath, Env: effEnv})
			manager := auth.New(auth.Options{Runner: app.Runner, Printer: app.Printer, GOOS: app.GOOS, Env: effEnv})
			doc := doctor.New(doctor.Options{
				Git: g, Mise: m,
				RemoteStatus: func(ctx context.Context, root string, snapshot gitx.Snapshot, contract misex.Contract, timeout time.Duration) (misex.RemoteStatusResult, error) {
					return app.remoteStatus(ctx, g, m, manager, root, snapshot, contract, "", "", timeout)
				},
			})
			report := doc.Run(ctx, targetDir, timeout)

			if app.Printer.IsJSON() {
				payload := doctorJSONOutput{
					RepoRoot:        report.RepoRoot,
					LocalPreviewURL: report.LocalPreviewURL,
					Checks:          report.Checks,
				}
				if !report.OK {
					payload.Error = &output.ErrorDetail{
						Code:    "doctor_failed",
						Message: "One or more repository contract checks failed.",
					}
				}
				if err := app.Printer.EnvelopeJSON(report.OK, "doctor", payload); err != nil {
					return err
				}
				if !report.OK {
					return NewError("doctor_failed", "One or more repository contract checks failed.").WithSilent()
				}
				return nil
			}

			failed := 0
			for _, check := range report.Checks {
				if check.Passed {
					app.Printer.Linef("✓ %s: %s", check.Name, check.Message)
					continue
				}
				failed++
				app.Printer.Linef("✗ %s: %s", check.Name, check.Message)
				if check.Hint != "" {
					app.Printer.Linef("  Hint: %s", check.Hint)
				}
			}

			app.Printer.Line("")
			if report.OK {
				app.Printer.Line("All repository checks passed.")
				return nil
			}

			app.Printer.Linef("%d of %d repository checks failed.", failed, len(report.Checks))
			return NewError("doctor_failed", "One or more repository contract checks failed.").WithSilent()
		},
	}

	f := cmd.Flags()
	f.StringVar(&dirFlag, "dir", "", "Path to the website repository to validate")
	f.DurationVar(&timeout, "timeout", misex.DefaultTaskTimeout, "Maximum time to wait for the remote lookup and each task check")

	return cmd
}
