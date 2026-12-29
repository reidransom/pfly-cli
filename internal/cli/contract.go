package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

// The literal managed assertion must match both effective HTTPS URLs. A
// different transport must never silently fall back to a generic deployment.
func managedTarget(dest, repository string) (gitx.RepoTarget, error) {
	origin, site, ok := strings.Cut(dest, "/git/")
	if !ok || dest != repository || !auth.ValidDashOrigin(origin) || !auth.ValidRepositoryPath("/git/"+site) {
		return gitx.RepoTarget{}, NewError(gitx.CodePushDestination, "Use the HTTPS checkout that matches PFLY_REPOSITORY in the website's root mise.toml.")
	}
	return gitx.ParseRepoTarget(dest, "")
}

func websiteRemoteChanged() error {
	return WrapError(gitx.CodeWorkspaceChanged, "The website remote changed. Review the destination before continuing.", gitx.ErrWorkspaceChanged)
}

func checkRemoteSelection(expected string, snapshot gitx.Snapshot, err error) error {
	if expected != "" && (errors.Is(err, gitx.ErrPushDestination) || err == nil && snapshot.Remote != expected) {
		return websiteRemoteChanged()
	}
	return err
}

// Pin the contract and selected remote before any writer inspects online refs.
func (w *lockedWorkspace) snapshot(ctx context.Context) (gitx.Snapshot, error) {
	contract, err := misex.ReadContract(w.root)
	if err != nil {
		return gitx.Snapshot{}, err
	}
	if w.remote != "" && w.contract != contract {
		return gitx.Snapshot{}, approvalStale()
	}
	w.contract = contract
	s, err := w.git.SnapshotWithContract(ctx, w.root, contract.Repository)
	if err := checkRemoteSelection(w.remote, s, err); err != nil {
		return s, err
	}
	w.remote = s.Remote
	return s, nil
}

// Re-read the effective URL and contract across project execution and review.
func (w *lockedWorkspace) bind(ctx context.Context, snapshot gitx.Snapshot) (string, gitx.RepoTarget, error) {
	var target gitx.RepoTarget
	destination, err := w.git.VerifyDestination(ctx, w.root, snapshot)
	if err != nil {
		return "", target, err
	}
	if err := w.verifyContract(); err != nil {
		return "", target, err
	}
	if w.destination != "" && w.destination != destination {
		return "", target, approvalStale()
	}
	if w.contract.Managed {
		target, err = managedTarget(destination, w.contract.Repository)
		if err != nil {
			return "", target, err
		}
	}
	w.destination = destination
	return destination, target, nil
}

func (w *lockedWorkspace) verifyContract() error {
	current, err := misex.ReadContract(w.root)
	if err != nil {
		return err
	}
	if w.contract != current {
		return approvalStale()
	}
	return nil
}

func (w *lockedWorkspace) checkReview(ctx context.Context, pending *pendingPublish) error {
	snapshot, err := w.snapshot(ctx)
	if err != nil || snapshot.Remote != pending.Plan.Remote ||
		snapshot.Revision != pending.Plan.Revision || snapshot.Branch != pending.Plan.SourceBranch {
		return approvalStale()
	}
	if err := snapshot.RequireCheckout(true); err != nil {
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
