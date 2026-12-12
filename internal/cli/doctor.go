package cli

import (
	"time"

	"github.com/spf13/cobra"

	"github.com/reidransom/pfly-cli/internal/doctor"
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
		Short: "Verify origin/main and the website's mise.toml tasks",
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

			effEnv := bs.EffectiveEnv()
			targetDir, err := app.resolveDir(dirFlag)
			if err != nil {
				return WrapError("workspace_error", "Could not determine the repository folder.", err).
					WithDetails(err.Error())
			}

			doc := doctor.New(doctor.Options{
				Runner:   app.Runner,
				Printer:  app.Printer,
				GitPath:  baseTools.GitPath,
				MisePath: baseTools.MisePath,
				Env:      effEnv,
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
