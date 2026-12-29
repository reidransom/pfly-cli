package cli

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

func newInitCommand(app *App) *cobra.Command {
	var dirFlag string
	cmd := &cobra.Command{
		Use:   "init <repository>",
		Short: "Start an empty Dash repository with main and placeholder without publishing",
		Long: `Create independent main and Coming Soon (placeholder) branches in an empty
Dash website repository. Use the site slug or canonical HTTPS Git URL. The new
folder opens on main. Run pfly preview there, or use Git to select placeholder.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := gitx.ParseRepoTarget(args[0], gitx.DefaultOrigin)
			if err != nil || (target.Kind != gitx.TargetKindSlug && target.Kind != gitx.TargetKindHTTPS) ||
				(args[0] != target.Slug && args[0] != target.Origin+"/git/"+target.Slug+".git") {
				return NewError(gitx.CodeInvalidRepoTarget, "Use a Dash website slug or its canonical HTTPS Git URL.")
			}
			main, err := misex.StarterFiles(target.Origin, target.Slug, "main")
			if err != nil {
				return NewError(gitx.CodeInvalidRepoTarget, err.Error())
			}
			placeholder, err := misex.StarterFiles(target.Origin, target.Slug, "placeholder")
			if err != nil {
				return NewError(gitx.CodeInvalidRepoTarget, err.Error())
			}
			ctx := cmd.Context()
			cwd, err := app.workingDir()
			if err != nil {
				return WrapError("workspace_error", "Could not determine the current folder.", err)
			}
			bs := app.newBootstrapper()
			tools, err := bs.EnsureBaseTools(ctx)
			if err != nil {
				return WrapError("bootstrap_failed", "Could not install required tools.", err).WithDetails(err.Error())
			}
			client := gitx.New(gitx.Options{Runner: app.Runner, Printer: app.Printer, GitPath: tools.GitPath, Env: bs.EffectiveEnv()})
			dir, err := client.ResolveTargetDir(ctx, target, dirFlag, cwd)
			if err != nil {
				return translateError(err, gitx.CodeInvalidRepoTarget, "Could not resolve website folder.")
			}
			if _, err := os.Lstat(dir); !os.IsNotExist(err) {
				return NewError(gitx.CodeTargetNotEmpty, "Choose a new folder for initialization. Existing folders are never replaced.")
			}
			if _, err := app.authServiceWithBootstrapper(bs).Login(ctx, auth.LoginOptions{Origin: target.Origin, NoBrowser: app.NoBrowser()}); err != nil {
				return WrapError("login_failed", "Could not connect to your account.", err).WithDetails(err.Error())
			}
			if err := client.InitWebsite(ctx, dir, target.RepoURL, main, placeholder); err != nil {
				return translateError(err, gitx.CodeGitCommand, "Could not initialize the website.")
			}
			if app.Printer.IsJSON() {
				return app.Printer.SuccessJSON("init", map[string]any{
					"workspace": dir, "branch": "main", "live_website_changed": false,
				})
			}
			app.Printer.Linef("Created main and placeholder. Your website is ready in %s on main.", dir)
			app.Printer.Line("Run pfly preview there, or use git switch placeholder to see Coming Soon.")
			app.Printer.Line("Nothing was published.")
			return nil
		},
	}
	cmd.Flags().StringVar(&dirFlag, "dir", "", "New folder for the website workspace")
	return cmd
}
