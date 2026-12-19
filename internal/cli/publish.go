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
		Short: "Publish a reviewed working version to the Live Website",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r := newDeploymentReport()
			r.Branch = gitx.DefaultLiveBranch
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
	if err := w.verifyContract(); err != nil {
		return err
	}
	intent, err := a.approvePublish(ctx, w, p)
	if err != nil {
		return err
	}
	if err := w.revalidatePublish(ctx, p); err != nil {
		return err
	}
	return w.applyPublish(ctx, r, p, intent, timeout)
}

func (w *lockedWorkspace) applyPublish(ctx context.Context, r *deploymentReport, p *publishPlan, intent string, timeout time.Duration) (err error) {
	checkout, err := w.git.SwitchForPublish(ctx, w.root, p.source, p.BaseRevision)
	undo := true
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		var restoreErr error
		r.WorkspaceBranch, restoreErr = w.git.RestorePublish(cleanup, w.root, checkout, undo)
		if restoreErr != nil {
			if err == nil {
				err = WrapError("workspace_restore_failed", "Your website was published, but the workspace could not be restored.", restoreErr)
				r.Recovery = "Do not publish again."
			}
			if r.WorkspaceBranch != "" {
				r.Recovery += " Your workspace is on " + r.WorkspaceBranch + "."
			}
			r.Recovery += " Check for unfinished changes and return to " + p.SourceBranch + " when safe."
		}
	}()
	if err != nil {
		r.Recovery = "Check your workspace before reviewing the publication again."
		return err
	}

	if _, _, err := w.bind(ctx, checkout.Live); err != nil {
		return err
	}
	if p.BaseRevision != p.Revision {
		r.Push, err = w.git.PushPublication(ctx, w.root, checkout.Live, p.destination, intent)
		if err != nil {
			undo, err = w.reconcilePublish(ctx, r, p, err)
			return err
		}
	}
	undo = false
	if err := w.verifyDeploy(ctx, checkout.Live); err != nil {
		r.Recovery = "Check your workspace and run pfly sync before reviewing the publication again."
		return err
	}
	if p.BaseRevision == p.Revision {
		r.Push = gitx.PushUpToDate
	}

	result, err := w.deploy(ctx, checkout.Live, intent, misex.DeployOptions{
		Revision: p.Revision, Branch: p.TargetBranch, Environment: "live", Timeout: timeout,
		TargetURL: p.TargetURL,
	})
	if err == nil && canonicalLiveURL(result.URL) != p.TargetURL {
		err = NewError(misex.CodeDeployUnverified, "The published address did not match the reviewed Live Website.")
	}
	r.recordDeploy(result, err)
	if intent != "" && err != nil {
		r.Recovery += " A new publication attempt requires fresh review and approval."
	}
	return err
}

// A lost push response never authorizes deployment. Inspect the actual origin
// even on interruption, with a separate budget from local restoration.
func (w *lockedWorkspace) reconcilePublish(ctx context.Context, r *deploymentReport, p *publishPlan, pushErr error) (undo bool, err error) {
	r.Recovery = "Check the online revision and run pfly sync before reviewing the publication again."
	if r.Push == gitx.PushNotAttempted {
		return true, pushErr
	}
	check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	tip, exists, err := w.git.RemoteHead(check, w.root, p.TargetBranch)
	if err != nil || !exists {
		r.Recovery = "Ask the developer to check the local and online live revisions before publishing again."
		return false, pushErr
	}
	if r.Push == gitx.PushUnknown && tip == p.Revision {
		r.Push = gitx.PushUpdated
		r.Recovery = "Run pfly status and review a new publication plan before continuing."
		return false, NewError("push_interrupted", "The reviewed revision is online, but publication was interrupted.")
	}
	if r.Push == gitx.PushRejected && tip == p.BaseRevision {
		r.Recovery = "Check your permission to publish before reviewing a new publication plan."
	}
	return tip == p.BaseRevision, pushErr
}
