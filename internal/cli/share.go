package cli

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

func newShareCommand(app *App) *cobra.Command {
	var dir, message string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "share",
		Short: "Save your working version online and update the Shared Preview",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r := newDeploymentReport()
			err := app.share(cmd.Context(), &r, dir, message, timeout)
			return r.render(app.Printer, "share", err)
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "Path inside your website workspace")
	cmd.Flags().StringVarP(&message, "message", "m", "Update website", "Message for the saved revision")
	cmd.Flags().DurationVar(&timeout, "timeout", misex.DefaultDeployTimeout, "Maximum time to update the Shared Preview")
	return cmd
}

func (a *App) share(ctx context.Context, r *deploymentReport, dir, message string, timeout time.Duration) error {
	if timeout <= 0 {
		return NewError("invalid_timeout", "Timeout must be greater than zero.")
	}
	if strings.TrimSpace(message) == "" {
		return NewError("invalid_message", "Provide a nonempty revision message or omit --message.")
	}
	w, err := a.lockWorkspace(ctx, dir)
	if err != nil {
		return err
	}
	defer w.Close()

	start, err := w.git.Snapshot(ctx, w.root)
	if err != nil {
		return err
	}
	r.WorkspaceBranch, r.Branch, r.Revision = start.Branch, start.Branch, start.Revision
	if err := start.RequireWorkingBranch(false); err != nil {
		return err
	}
	if _, _, err := w.bind(ctx, start); err != nil {
		return err
	}
	if w.contract.Managed && !auth.ValidTaskRevision(start.Branch, start.Revision) {
		return NewError("invalid_branch", "Choose a supported website branch before sharing.")
	}
	if err := w.prepareDeploy(ctx); err != nil {
		return err
	}

	if _, _, err := w.bind(ctx, start); err != nil {
		return err
	}
	saved, created, err := w.git.SaveWorkingVersion(ctx, w.root, start, message)
	r.WorkspaceBranch, r.CommitCreated = saved.Branch, created
	if created {
		r.Revision = saved.Revision
	}
	if err != nil {
		r.recordSaveFailure(err, "sharing")
		return err
	}
	if _, _, err := w.bind(ctx, saved); err != nil {
		return err
	}
	r.Push, err = w.git.Push(ctx, w.root, saved, true)
	if err == nil {
		err = w.verifyDeploy(ctx, saved)
	}
	if err != nil {
		if current, checkErr := w.git.CurrentBranch(ctx, w.root); checkErr == nil || errors.Is(checkErr, gitx.ErrDetachedHead) {
			r.WorkspaceBranch = current
		}
		switch {
		case errors.Is(err, gitx.ErrSyncRequired):
			r.Recovery = "Run pfly sync, review the changes and run pfly share again."
		case errors.Is(err, gitx.ErrAccessDenied):
			r.Recovery = "Run pfly login or ask the website owner for permission to save changes online."
		default:
			r.Recovery = "Check the working version and your connection before running pfly share again."
			if errors.Is(err, gitx.ErrPushUnknown) {
				r.humanRecovery = "Check the online version and your connection before running pfly share again."
			}
		}
		return err
	}

	result, err := w.deploy(ctx, saved, "", misex.DeployOptions{
		Revision: saved.Revision, Branch: saved.Branch, Environment: "preview", Timeout: timeout,
	})
	r.recordDeploy(result, err)
	return err
}
