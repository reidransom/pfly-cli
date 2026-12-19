package cli

import (
	"context"

	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

// Bind a writer to the first complete root contract and effective Git URL it
// sees. Re-read both across project execution and review boundaries.
func (w *lockedWorkspace) bind(ctx context.Context, snapshot gitx.Snapshot) (string, gitx.RepoTarget, error) {
	var target gitx.RepoTarget
	destination, err := w.git.VerifyDestination(ctx, w.root, snapshot)
	if err != nil {
		return "", target, err
	}
	contract, err := misex.ReadContract(w.root)
	if err != nil {
		return "", target, err
	}
	if w.destination != "" && (w.contract != contract || w.destination != destination) {
		return "", target, approvalStale()
	}
	if contract.Managed {
		target, err = managedTarget(destination, contract.Repository)
		if err != nil {
			return "", target, err
		}
	}
	w.contract, w.destination = contract, destination
	return destination, target, nil
}

func (w *lockedWorkspace) verifyContract() error {
	current, err := misex.ReadContract(w.root)
	if err != nil {
		return err
	}
	if w.destination == "" || w.contract != current {
		return approvalStale()
	}
	return nil
}

func (w *lockedWorkspace) checkReview(ctx context.Context, pending *pendingPublish) error {
	snapshot, err := w.git.Snapshot(ctx, w.root)
	if err != nil {
		return err
	}
	destination, _, err := w.bind(ctx, snapshot)
	if err != nil {
		return err
	}
	p := pending.Plan
	p.contract, p.destination, p.source = w.contract, destination, snapshot
	if pending.Fingerprint != p.fingerprint() {
		return approvalStale()
	}
	return nil
}
