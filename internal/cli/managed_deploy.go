package cli

import (
	"context"
	"errors"

	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/hosting"
	"github.com/reidransom/pfly-cli/internal/misex"
)

// A hosting key is never a Git ref. This step also precedes creation of a
// missing preview: a failed push must not allocate a destination.
func (w *lockedWorkspace) syncForDeploy(ctx context.Context, r *deploymentReport, s gitx.Snapshot) error {
	if _, _, err := w.bind(ctx, s); err != nil {
		return err
	}
	var err error
	// Check the original workspace too, not just the temporary build root.
	// Neither a push hook nor a later website task may substitute the client.
	if w.contract.Managed {
		if err := w.mise.PinTakeoff(w.root); err != nil {
			return WrapError("takeoff_unavailable", "Install a trusted Takeoff executable outside the website before deploying.", err)
		}
	}
	r.Push, err = w.git.SyncCheckout(ctx, w.root, s)
	if err == nil {
		return w.verifyContract()
	}
	switch {
	case s.Branch == "":
		r.Recovery = "Use Git to check out a commit reachable from a website branch or tag."
	case errors.Is(err, gitx.ErrSyncRequired):
		r.Recovery = "Run pfly sync and review your changes before trying again."
	case errors.Is(err, gitx.ErrAccessDenied):
		r.Recovery = "Run pfly login or ask the website owner for permission to save changes online."
	case errors.Is(err, gitx.ErrPushUnknown):
		r.Recovery = "Check the online version and your connection before trying again."
	default:
		r.Recovery = "Check your checkout and website remote before trying again."
	}
	return err
}

func (w *lockedWorkspace) deploy(ctx context.Context, r *deploymentReport, s gitx.Snapshot, dest hosting.Selection, opts misex.DeployOptions) error {
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()
	if _, _, err := w.bind(ctx, s); err != nil {
		return err
	}
	if !w.contract.Managed {
		result, err := w.mise.RunDeploy(ctx, w.root, opts)
		if err == nil && opts.Environment == "live" && canonicalLiveURL(result.URL) != opts.TargetURL {
			err = NewError(misex.CodeDeployUnverified, "The published address did not match the reviewed Live Website.")
		}
		r.recordDeploy(result, err)
		return err
	}
	if dest.State != "ready" || (opts.Environment == "live") != (dest.Branch == gitx.DefaultLiveBranch) {
		return approvalStale()
	}
	opts.Branch, opts.TargetURL, opts.Revision = dest.Branch, dest.URL, s.Revision
	var result misex.DeployResult
	finalizing := false
	err := w.git.WithBuildTree(ctx, w.root, s, func(root string) error {
		if err := w.checkBuildContract(root); err != nil {
			return err
		}
		client, err := w.hostingClient(ctx, s)
		if err != nil {
			return err
		}
		if err := checkSelection(ctx, client, dest); err != nil {
			return err
		}
		phase := misex.ManagedOptions{DeployOptions: opts, Origin: client.Origin, Site: client.Site, Token: client.Token}
		phase.CDNURL, err = w.mise.RunPrepare(ctx, root, phase)
		if err != nil {
			return err
		}
		phase.Token = ""
		if err := w.mise.PrepareWorkspace(ctx, root); err != nil {
			return err
		}
		if err := w.checkBuildContract(root); err != nil {
			return err
		}
		if err := w.git.VerifyCheckout(ctx, w.root, s); err != nil {
			return err
		}
		if err := w.mise.RunBuild(ctx, root, phase); err != nil {
			return err
		}
		client, err = w.hostingClient(ctx, s)
		if err != nil {
			return err
		}
		if err := w.git.VerifyLocal(ctx, w.root, s); err != nil {
			return err
		}
		phase.Token = client.Token
		if err := w.checkBuildContract(root); err != nil {
			return err
		}
		result, err = w.mise.RunUpload(ctx, root, phase)
		if err != nil {
			return err
		}
		phase.UploadID = result.UploadID
		if err := w.recordSource(ctx, s, dest, phase.UploadID); err != nil {
			return err
		}
		client, err = w.hostingClient(ctx, s)
		if err != nil {
			return err
		}
		if err := checkSelection(ctx, client, dest); err != nil {
			return err
		}
		if err := w.git.VerifyCheckout(ctx, w.root, s); err != nil {
			return err
		}
		if err := w.checkBuildContract(root); err != nil {
			return err
		}
		phase.Token = client.Token
		finalizing = true
		final, err := w.mise.RunFinalize(ctx, root, phase)
		final.UploadID = phase.UploadID
		if err != nil {
			final.OperationID = firstNonEmpty(final.OperationID, result.OperationID)
			final.ManifestID = firstNonEmpty(final.ManifestID, result.ManifestID)
		}
		result = final
		if err != nil {
			return err
		}
		return w.confirmSelection(ctx, r, s, dest, phase.UploadID)
	})
	r.recordDeploy(result, err)
	if err != nil && !finalizing && !errors.Is(err, misex.ErrDeployUnverified) {
		r.Deploy = "failed"
		r.LiveWebsiteChanged = new(bool)
	}
	return err
}

// Only the original upload can receive the checkout evidence. A lost or
// mismatched acknowledgement never authorizes a second write or finalize.
func (w *lockedWorkspace) recordSource(ctx context.Context, s gitx.Snapshot, dest hosting.Selection, uploadID string) error {
	client, err := w.hostingClient(ctx, s)
	if err != nil {
		return err
	}
	if err := w.git.VerifyLocal(ctx, w.root, s); err != nil {
		return err
	}
	if err := client.Record(ctx, dest, uploadID, s.Revision, s.Branch); err != nil {
		return WrapError("source_unverified", "Could not verify the source recorded for this upload. Publication stopped.", err)
	}
	return nil
}

func (w *lockedWorkspace) checkBuildContract(root string) error {
	contract, err := misex.ReadContract(root)
	if err != nil {
		return err
	}
	if contract != w.contract {
		return approvalStale()
	}
	return w.verifyContract()
}

// A successful transfer is not proof of what is serving. Read one coherent
// snapshot and never attach a competing or rolled-back release to our upload.
func (w *lockedWorkspace) confirmSelection(ctx context.Context, r *deploymentReport, s gitx.Snapshot, dest hosting.Selection, uploadID string) error {
	client, err := w.hostingClient(ctx, s)
	if err != nil {
		return err
	}
	selected, err := client.Selection(ctx, dest.Branch)
	if err != nil || !sameDestination(dest, selected) || selected.Generation != dest.Generation+1 ||
		selected.UploadID != uploadID || selected.ReleaseID == nil || selected.Source == nil ||
		selected.Source.Commit != s.Revision || selected.Source.SourceBranch != s.Branch {
		return NewError(misex.CodeDeployUnverified, "Could not verify that this upload is the selected website release.")
	}
	r.Name, r.Generation, r.ReleaseID, r.Source = selected.Name, &selected.Generation, selected.ReleaseID, selected.Source
	return nil
}

func sameDestination(a, b hosting.Selection) bool {
	return a.Site == b.Site && a.Branch == b.Branch && a.Name == b.Name && a.URL == b.URL && b.State == "ready"
}

func checkSelection(ctx context.Context, client *hosting.Client, expected hosting.Selection) error {
	current, err := client.Selection(ctx, expected.Branch)
	if err != nil || !sameDestination(expected, current) || current.Generation != expected.Generation {
		return NewError("destination_changed", "Could not verify the original hosting destination and generation. Check pfly status before continuing.")
	}
	return nil
}
