package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const pendingPublishLifetime = 30 * time.Minute

type pendingPublish struct {
	Plan                publishPlan `json:"plan"`
	Remote              string      `json:"remote"`
	ContractFingerprint string      `json:"contract_fingerprint"`
	Fingerprint         string      `json:"fingerprint"`
	ExpiresAt           time.Time   `json:"expires_at"`
}

// Store a digest of the repository URLs so credentials in Git configuration
// never get copied into the pending plan.
func (p *publishPlan) fingerprint() string {
	data, _ := json.Marshal([]string{
		"pfly-publish-v2", p.source.Remote, p.source.Origin, p.destination, p.SourceBranch,
		p.Revision, p.BaseRevision, p.TargetBranch, p.TargetURL,
		p.contract.Repository, p.contract.Fingerprint,
	})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (w *lockedWorkspace) pendingPublishPath(ctx context.Context) (string, error) {
	dir, err := w.git.WorktreeGitDir(ctx, w.root)
	if err != nil {
		return "", pendingPublishError(err)
	}
	return filepath.Join(dir, "pfly", "pending-publish.json"), nil
}

func pendingPublishError(err error) error {
	return WrapError("pending_publish_unavailable", "Could not access the pending publication review.", err)
}

func (w *lockedWorkspace) savePendingPublish(ctx context.Context, p *publishPlan) error {
	path, err := w.pendingPublishPath(ctx)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return pendingPublishError(err)
	}
	f, err := os.CreateTemp(dir, "pending-publish-*")
	if err != nil {
		return pendingPublishError(err)
	}
	defer os.Remove(f.Name())
	pending := pendingPublish{
		Plan: *p, Remote: p.source.Remote, ContractFingerprint: p.contract.Fingerprint,
		Fingerprint: p.fingerprint(), ExpiresAt: time.Now().Add(pendingPublishLifetime),
	}
	writeErr := json.NewEncoder(f).Encode(pending)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return pendingPublishError(err)
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return pendingPublishError(err)
	}
	return nil
}

// A confirmation attempt consumes the saved review under the writer lock.
func (w *lockedWorkspace) takePendingPublish(ctx context.Context) (*pendingPublish, error) {
	path, err := w.pendingPublishPath(ctx)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, NewError("approval_stale", "There is no pending publication to confirm. Review the publication first.")
	}
	if err != nil {
		return nil, pendingPublishError(err)
	}
	if err := os.Remove(path); err != nil {
		return nil, pendingPublishError(err)
	}
	var pending pendingPublish
	if json.Unmarshal(data, &pending) != nil || !time.Now().Before(pending.ExpiresAt) {
		return nil, NewError("approval_stale", "The saved publication review is invalid or expired. Review the publication again.")
	}
	return &pending, nil
}

func (w *lockedWorkspace) clearPendingPublish(ctx context.Context) error {
	path, err := w.pendingPublishPath(ctx)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return pendingPublishError(err)
	}
	return nil
}
