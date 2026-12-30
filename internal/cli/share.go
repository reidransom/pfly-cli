package cli

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/hosting"
	"github.com/reidransom/pfly-cli/internal/misex"
)

func newShareCommand(app *App) *cobra.Command {
	var dir, message, name string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "share",
		Short: "Share the current checkout at a stable preview address",
		Long:  "Save local edits and share the current checkout. A preview name selects an address, not a Git revision. Use --name for detached HEAD or a branch that cannot be used as a preview name.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r := newDeploymentReport()
			if cmd.Flags().Changed("name") && name == "" {
				return invalidPreviewName()
			}
			err := app.share(cmd.Context(), &r, dir, message, name, timeout)
			return r.render(app.Printer, "share", err)
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "Path inside your website workspace")
	cmd.Flags().StringVar(&name, "name", "", "Shared Preview name (defaults to the current branch)")
	cmd.Flags().StringVarP(&message, "message", "m", "Update website", "Message for the saved revision")
	cmd.Flags().DurationVar(&timeout, "timeout", misex.DefaultDeployTimeout, "Maximum time to update the Shared Preview")
	return cmd
}

func validatePreview(site, name string) error {
	if !hosting.ValidPreviewName(site, name) {
		if !auth.ValidSiteLabel(site) {
			return NewError("invalid_site_label", "Ask an authorized administrator to rename this site before using Shared Previews.")
		}
		return invalidPreviewName()
	}
	return nil
}

func invalidPreviewName() error {
	return NewError("invalid_preview_name", "Use --name with a valid Shared Preview name, such as --name client.")
}

func (a *App) share(ctx context.Context, r *deploymentReport, dir, message, name string, timeout time.Duration) error {
	if timeout <= 0 {
		return NewError("invalid_timeout", "Timeout must be greater than zero.")
	}
	if strings.TrimSpace(message) == "" {
		return NewError("invalid_message", "Provide a nonempty revision message or omit --message.")
	}
	ctx, stop := context.WithTimeout(ctx, timeout)
	defer stop()
	w, err := a.lockWorkspace(ctx, dir)
	if err != nil {
		return err
	}
	defer w.Close()
	s, err := w.snapshot(ctx)
	if err != nil {
		return err
	}
	r.WorkspaceBranch, r.Branch, r.Revision = s.Branch, s.Branch, s.Revision
	if err := s.RequireCheckout(false); err != nil {
		return err
	}
	_, target, err := w.bind(ctx, s)
	if err != nil {
		return err
	}
	if w.mise == nil {
		return NewError("mise_missing", "Run pfly open to prepare your website workspace.")
	}
	var dest hosting.Selection
	var create bool
	if w.contract.Managed {
		if name == "" {
			name = s.Branch
		}
		if err := validatePreview(target.Slug, name); err != nil {
			return err
		}
		dest, err = w.previewDestination(ctx, s, name, false)
		create = errors.Is(err, hosting.ErrPreviewNotFound)
		if err != nil && !create {
			return err
		}
	} else {
		if name != "" {
			return NewError("name_unsupported", "Only a managed website can share a named preview.")
		}
		if err := s.RequireWorkingBranch(false); err != nil {
			return err
		}
		if s.Branch == gitx.DefaultLiveBranch {
			return NewError(gitx.CodeInvalidBranchName, "This provider reserves main for live deployments.")
		}
		if err := w.prepareDeploy(ctx); err != nil {
			return err
		}
	}
	if s.Dirty {
		s, r.CommitCreated, err = w.git.SaveWorkingVersion(ctx, w.root, s, message)
		r.WorkspaceBranch, r.Revision = s.Branch, s.Revision
		if err != nil {
			r.recordSaveFailure(err, "sharing")
			return err
		}
	}
	if err := w.syncForDeploy(ctx, r, s); err != nil {
		return err
	}
	if create {
		dest, err = w.previewDestination(ctx, s, name, true)
		if err != nil {
			return err
		}
		if dest.ReleaseID != nil || dest.Generation != 0 {
			return NewError("destination_changed", "This preview was shared by someone else. Check pfly status --name "+name+" before continuing.")
		}
	}
	// Provisioning can survive a failed build. Only the original selection
	// tells us whether this is the first release for the address.
	firstRelease := w.contract.Managed && dest.ReleaseID == nil
	err = w.deploy(ctx, r, s, dest, misex.DeployOptions{Revision: s.Revision, Branch: s.Branch, Environment: "preview", Timeout: timeout})
	if err != nil || !firstRelease {
		return err
	}
	ready := a.readiness.wait(ctx, dest.URL)
	r.HTTPSReady = &ready
	if !ready {
		r.Recovery = "Check pfly status --upload " + r.UploadID + " and pfly status --name " + dest.Name + ". Do not share again to check."
		return NewError("https_not_ready", "The release was selected, but pFly could not verify HTTPS for the Shared Preview.")
	}
	return nil
}

func (w *lockedWorkspace) previewDestination(ctx context.Context, s gitx.Snapshot, name string, create bool) (hosting.Selection, error) {
	client, err := w.hostingClient(ctx, s)
	if err != nil {
		return hosting.Selection{}, err
	}
	if create {
		if err := w.git.VerifyCheckout(ctx, w.root, s); err != nil {
			return hosting.Selection{}, err
		}
	}
	dest, err := client.Preview(ctx, name, create)
	if !create && errors.Is(err, hosting.ErrPreviewNotFound) {
		return dest, err
	}
	if err != nil || dest.State != "ready" || dest.Branch == gitx.DefaultLiveBranch {
		return hosting.Selection{}, NewError("preview_unavailable", "Could not verify this Shared Preview. Check the name and your publishing access.")
	}
	return dest, nil
}
