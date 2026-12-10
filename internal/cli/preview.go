package cli

import (
	"time"

	"github.com/spf13/cobra"

	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

type previewJSONOutput struct {
	Workspace          string `json:"workspace"`
	Branch             string `json:"branch"`
	LocalPreviewURL    string `json:"local_preview_url"`
	LiveWebsiteChanged bool   `json:"live_website_changed"`
}

func newPreviewCommand(app *App) *cobra.Command {
	var (
		dirFlag    string
		branchFlag string
		timeout    time.Duration
	)

	cmd := &cobra.Command{
		Use:   "preview",
		Short: "Start Local Preview for your website",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()

			if timeout <= 0 {
				return NewError("invalid_timeout", "Timeout must be greater than zero.")
			}

			if branchFlag != "" {
				if err := gitx.ValidateBranchName(branchFlag); err != nil {
					return translateError(err, gitx.CodeInvalidBranchName, "Invalid working version name.")
				}
			}

			bs := app.newBootstrapper()
			baseTools, err := bs.EnsureBaseTools(ctx)
			if err != nil {
				return WrapError("bootstrap_failed", "Could not install required tools.", err).
					WithDetails(err.Error())
			}

			effEnv := bs.EffectiveEnv()
			startDir, err := app.resolveDir(dirFlag)
			if err != nil {
				return WrapError("workspace_error", "Could not determine the website folder.", err).
					WithDetails(err.Error())
			}

			gitClient := gitx.New(gitx.Options{
				Runner:  app.Runner,
				Printer: app.Printer,
				GitPath: baseTools.GitPath,
				Env:     effEnv,
			})

			repoRoot, err := gitClient.RepoRoot(ctx, startDir)
			if err != nil {
				return translateError(err, gitx.CodeNotGitRepo, "This folder is not a website workspace.")
			}

			branchRes, err := gitClient.EnsureWorkingBranch(ctx, repoRoot, branchFlag)
			if err != nil {
				return translateError(err, gitx.CodeGitCommand, "Could not prepare your working version.")
			}

			miseClient := misex.New(misex.Options{
				Runner:   app.Runner,
				Printer:  app.Printer,
				MisePath: baseTools.MisePath,
				Env:      effEnv,
			})

			if err := miseClient.TrustRoot(ctx, repoRoot); err != nil {
				return translateError(err, misex.CodeMiseTrustFailed, "Could not prepare your website workspace.")
			}

			previewRes, err := miseClient.RunPreview(ctx, repoRoot, timeout)
			if err != nil {
				return translateError(err, misex.CodePreviewFailed, "Could not start Local Preview.")
			}

			if !app.NoBrowser() && !app.Printer.IsJSON() {
				if err := app.browserOpener(effEnv).Open(ctx, previewRes.URL); err != nil {
					app.Printer.Verbosef("could not open browser automatically: %v", err)
				}
			}

			if app.Printer.IsJSON() {
				return app.Printer.SuccessJSON("preview", previewJSONOutput{
					Workspace:          repoRoot,
					Branch:             branchRes.Branch,
					LocalPreviewURL:    previewRes.URL,
					LiveWebsiteChanged: false,
				})
			}

			app.Printer.Step("Starting Local Preview")
			app.Printer.Line("")
			app.Printer.Linef("Local Preview: %s", previewRes.URL)
			app.Printer.Line("")
			app.Printer.Line("Your Live Website has not changed.")
			return nil
		},
	}

	f := cmd.Flags()
	f.StringVar(&dirFlag, "dir", "", "Path inside your website workspace")
	f.StringVar(&branchFlag, "branch", "", "Working version name")
	f.DurationVar(&timeout, "timeout", misex.DefaultTaskTimeout, "Maximum time to wait for Local Preview")

	return cmd
}
