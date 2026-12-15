package cli

import (
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

type openJSONOutput struct {
	Workspace          string `json:"workspace"`
	Branch             string `json:"branch"`
	LocalPreviewURL    string `json:"local_preview_url"`
	LiveWebsiteChanged bool   `json:"live_website_changed"`
}

func newOpenCommand(app *App) *cobra.Command {
	var (
		dirFlag    string
		branchFlag string
	)

	cmd := &cobra.Command{
		Use:   "open <repository>",
		Short: "Prepare and open a website workspace",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()

			target, err := gitx.ParseRepoTarget(args[0], gitx.DefaultOrigin)
			if err != nil {
				return translateError(err, gitx.CodeInvalidRepoTarget, "Invalid website repository.")
			}

			requestedBranch := ""
			if cmd.Flags().Changed("branch") {
				requestedBranch = branchFlag
				if err := gitx.ValidateBranchName(requestedBranch); err != nil {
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
			gitClient := gitx.New(gitx.Options{
				Runner:  app.Runner,
				Printer: app.Printer,
				GitPath: baseTools.GitPath,
				Env:     effEnv,
			})

			cwd, err := app.workingDir()
			if err != nil {
				return WrapError("workspace_error", "Could not determine the current folder.", err).
					WithDetails(err.Error())
			}

			targetDir, err := gitClient.ResolveTargetDir(ctx, target, dirFlag, cwd)
			if err != nil {
				return translateError(err, gitx.CodeInvalidRepoTarget, "Could not resolve website folder.")
			}

			var authenticated bool
			if needsR2wareAuth(target) {
				authSvc := app.authServiceWithBootstrapper(bs)
				if _, err := authSvc.Login(ctx, auth.LoginOptions{
					Origin:    target.Origin,
					NoBrowser: app.NoBrowser(),
				}); err != nil {
					return WrapError("login_failed", "Could not connect to your account.", err).
						WithDetails(err.Error())
				}
				authenticated = true
			}

			cloneRes, err := gitClient.CloneOrReuse(ctx, target.RepoURL, targetDir)
			if err != nil {
				return translateError(err, gitx.CodeGitCommand, "Could not download your website.")
			}

			branchRes, err := gitClient.EnsureWorkingBranch(ctx, cloneRes.Dir, requestedBranch)
			if err != nil {
				return translateError(err, gitx.CodeGitCommand, "Could not prepare your working version.")
			}

			miseClient := misex.New(misex.Options{
				Runner:   app.Runner,
				Printer:  app.Printer,
				MisePath: baseTools.MisePath,
				Env:      effEnv,
			})

			if err := miseClient.PrepareWorkspace(ctx, cloneRes.Dir); err != nil {
				return translateError(err, misex.CodeMiseInstall, "Could not prepare your website workspace.")
			}

			previewRes, err := miseClient.RunPreview(ctx, cloneRes.Dir, misex.DefaultTaskTimeout)
			if err != nil {
				return translateError(err, misex.CodePreviewFailed, "Could not start Local Preview.")
			}

			if !app.NoBrowser() && !app.Printer.IsJSON() {
				if err := app.browserOpener(effEnv).Open(ctx, previewRes.URL); err != nil {
					app.Printer.Verbosef("could not open browser automatically: %v", err)
				}
			}

			if app.Printer.IsJSON() {
				return app.Printer.SuccessJSON("open", openJSONOutput{
					Workspace:          cloneRes.Dir,
					Branch:             branchRes.Branch,
					LocalPreviewURL:    previewRes.URL,
					LiveWebsiteChanged: false,
				})
			}

			app.Printer.Step("Preparing your website workspace")
			app.Printer.Step("Installing required tools")
			if authenticated {
				app.Printer.Step("Connecting to your account")
			}
			if cloneRes.Cloned {
				app.Printer.Step("Downloading your website")
			} else {
				app.Printer.Step("Using your existing website workspace")
			}
			app.Printer.Step("Starting Local Preview")
			app.Printer.Line("")
			app.Printer.Line("Your website is ready to edit.")
			app.Printer.Line("")
			app.Printer.Linef("Local Preview: %s", previewRes.URL)
			app.Printer.Line("")
			app.Printer.Line("Your Live Website has not changed.")
			return nil
		},
	}

	f := cmd.Flags()
	f.StringVar(&dirFlag, "dir", "", "Target folder for your website workspace")
	f.StringVar(&branchFlag, "branch", gitx.DefaultWorkingBranch, "Working version name")

	return cmd
}

// needsR2wareAuth reports whether opening target requires r2ware account authentication.
// Local paths, bare repos, file:// URLs, SSH remotes, and non-r2ware HTTPS hosts do not.
func needsR2wareAuth(target gitx.RepoTarget) bool {
	switch target.Kind {
	case gitx.TargetKindSlug:
		return true
	case gitx.TargetKindHTTPS:
		u, err := url.Parse(target.Origin)
		if err != nil {
			return false
		}
		host := strings.ToLower(strings.TrimSpace(u.Hostname()))
		return host == "r2ware.dev" || strings.HasSuffix(host, ".r2ware.dev")
	default:
		return false
	}
}
