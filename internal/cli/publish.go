package cli

import (
	"context"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

const defaultPublishMessage = "Update website"

func newPublishCommand(app *App) *cobra.Command {
	var dir, message string
	var confirm bool
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "publish",
		Short: "Review the current checkout and publish it to the Live Website",
		Long:  "Save local edits on the current branch and review the exact revision and live address. Confirm before saving online or publishing. To publish an existing tag or commit, check it out with Git first.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r := newDeploymentReport()
			err := app.publish(cmd.Context(), &r, dir, message, cmd.Flags().Changed("message"), confirm, timeout)
			return r.render(app.Printer, "publish", err)
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "Path inside your website workspace")
	cmd.Flags().StringVarP(&message, "message", "m", defaultPublishMessage, "Message for any saved revision")
	cmd.Flags().BoolVar(&confirm, "confirm", false, "Publish the pending reviewed plan")
	cmd.Flags().DurationVar(&timeout, "timeout", misex.DefaultDeployTimeout, "Maximum time to publish the Live Website")
	return cmd
}

func (a *App) publish(ctx context.Context, r *deploymentReport, dir, message string, messageChanged, confirm bool, timeout time.Duration) error {
	if timeout <= 0 {
		return NewError("invalid_timeout", "Timeout must be greater than zero.")
	}
	if confirm && messageChanged {
		return NewError("invalid_flags", "Do not pass --message with --confirm.")
	}
	if !confirm && strings.TrimSpace(message) == "" {
		return NewError("invalid_message", "Provide a nonempty revision message or omit --message.")
	}
	w, err := a.lockWorkspace(ctx, dir)
	if err != nil {
		return err
	}
	defer w.Close()

	p, err := a.reviewPublish(ctx, w, r, confirm, message)
	if err != nil {
		return err
	}
	if err := w.syncForDeploy(ctx, r, p.source); err != nil {
		return err
	}
	return w.deploy(ctx, r, p.source, p.live, misex.DeployOptions{
		Branch: gitx.DefaultLiveBranch, Environment: "live", Revision: p.Revision,
		TargetURL: p.TargetURL, Timeout: timeout,
	})
}
