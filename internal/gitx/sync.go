package gitx

import (
	"context"
	"errors"
	"strings"
	"time"
)

const CodeSyncConflict = "sync_conflict"

var ErrSyncConflict = errors.New("conflicting website changes")

// SyncResult describes retained progress. Integrated names only sources that
// advanced the working version, in integration order.
type SyncResult struct {
	Branch           string   `json:"branch"`
	Before           string   `json:"before"`
	After            string   `json:"after"`
	Changed          bool     `json:"changed"`
	Integrated       []string `json:"integrated"`
	FailedSource     string   `json:"failed_source,omitempty"`
	ConflictingFiles []string `json:"conflicting_files,omitempty"`
	MergeAborted     bool     `json:"merge_aborted,omitempty"`
	Recovery         string   `json:"recovery,omitempty"`
	origin           string
}

// Sync fetches both tips before integrating either. The caller must hold the
// writer lock through preparation of any updated project configuration.
func (c *Client) Sync(ctx context.Context, dir string) (SyncResult, error) {
	start, err := c.Snapshot(ctx, dir)
	r := SyncResult{origin: start.Origin, Branch: start.Branch, Before: start.Revision, After: start.Revision, Integrated: []string{}}
	if err != nil {
		return r, err
	}
	if err := start.RequireWorkingBranch(true); err != nil {
		return r, err
	}
	heads, err := c.Fetch(ctx, dir, start.Branch)
	if err != nil {
		return r, err
	}
	for _, tip := range []struct{ name, oid string }{{start.Branch, heads.Working}, {DefaultLiveBranch, heads.Main}} {
		if tip.oid == "" {
			continue
		}
		r.FailedSource = "origin/" + tip.name
		contained, err := c.IsAncestor(ctx, dir, tip.oid, r.After)
		if err != nil {
			return r, err
		}
		s, err := c.Snapshot(ctx, dir)
		if err != nil {
			return r, err
		}
		if s.Origin != start.Origin || s.Branch != start.Branch || s.Revision != r.After ||
			s.OriginMain != heads.Main || (heads.Working != "" && s.OriginBranch != heads.Working) {
			return r, newError(CodeWorkspaceChanged, ErrWorkspaceChanged, "The workspace changed during sync. Check its status before trying again.", "")
		}
		if err := s.RequireWorkingBranch(true); err != nil {
			return r, err
		}
		if contained {
			r.FailedSource = ""
			continue
		}
		if err := c.mergeSyncTip(ctx, dir, s, tip.oid, &r); err != nil {
			return r, err
		}
	}
	return r, nil
}

func (c *Client) mergeSyncTip(ctx context.Context, dir string, before Snapshot, oid string, r *SyncResult) error {
	// Override merge.ff, merge.autoStash and per-branch defaults. Use the
	// fetched OID even if another client updates a tracking ref mid-merge.
	res, mergeErr := c.execGit(ctx, dir, "merge", "--ff", "--no-squash", "--commit",
		"--no-edit", "--no-autostash", "--no-overwrite-ignore", oid)

	// Even on interruption inspect the outcome and finish safe cleanup.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	after, err := c.Snapshot(cleanup, dir)
	if err != nil || after.Branch != before.Branch || after.Origin != before.Origin {
		r.Recovery = "Check the workspace for unfinished changes before trying again."
		return newError(CodeWorkspaceChanged, ErrWorkspaceChanged, "Could not verify the workspace after sync.", "")
	}
	if mergeErr != nil && after.Revision == before.Revision {
		if after.Operation != "" {
			r.Recovery = "An update is unfinished. Ask the developer to inspect and finish or cancel it before continuing."
			// Git reports conflicts with exit 1. A killed process may also
			// leave a merge pending. Don't abort unrelated operations.
			if after.Operation != "MERGE_HEAD" || (res.ExitCode != 1 && res.ExitCode != -1) {
				return newError(CodeOperationInProgress, ErrOperationInProgress, "Could not verify the unfinished update.", "")
			}
			return c.recoverMerge(cleanup, dir, before, oid, r)
		}
		if after.Dirty {
			r.Recovery = "Check the changes left in your workspace before trying again."
		}
		return classifyGitError("integrate saved changes", res, mergeErr)
	}
	// A fast-forward ends at the exact tip. A new merge must have precisely
	// these two parents, in order. Never adopt an unrelated concurrent edit.
	if after.Revision != oid {
		parents, err := c.runGit(cleanup, dir, "rev-list", "--parents", "-1", after.Revision, "--")
		if err != nil || strings.TrimSpace(parents.Stdout) != after.Revision+" "+before.Revision+" "+oid {
			return newError(CodeWorkspaceChanged, ErrWorkspaceChanged, "The working version changed unexpectedly during sync.", "")
		}
	}
	r.After, r.Changed = after.Revision, true
	r.Integrated = append(r.Integrated, r.FailedSource)
	r.FailedSource = ""
	return after.RequireWorkingBranch(true)
}

// SyncConfigChanged checks the retained revisions, including partial progress,
// and verifies the checkout again before the caller trusts a new configuration.
func (c *Client) SyncConfigChanged(ctx context.Context, dir string, r SyncResult) (bool, error) {
	diff, err := c.execGit(ctx, dir, "diff", "--quiet", "--no-ext-diff", r.Before, r.After, "--", "mise.toml")
	if err == nil {
		return false, nil
	}
	if diff.ExitCode != 1 {
		return false, classifyGitError("check updated configuration", diff, err)
	}
	s, err := c.Snapshot(ctx, dir)
	if err != nil {
		return false, err
	}
	if s.Origin != r.origin || s.Branch != r.Branch || s.Revision != r.After {
		return false, newError(CodeWorkspaceChanged, ErrWorkspaceChanged, "The workspace changed before setup.", "")
	}
	return true, s.RequireWorkingBranch(true)
}

func (c *Client) recoverMerge(ctx context.Context, dir string, before Snapshot, oid string, r *SyncResult) error {
	paths, err := c.runGit(ctx, dir, "diff", "--name-only", "--diff-filter=U", "-z", "--")
	if err != nil {
		return err
	}
	// Verify both sides immediately before aborting. The writer lock doesn't
	// prevent another Git client from starting its own operation.
	refs, err := c.runGit(ctx, dir, "rev-parse", "--revs-only", "HEAD", "ORIG_HEAD", "MERGE_HEAD")
	if err != nil || strings.TrimSpace(refs.Stdout) != before.Revision+"\n"+before.Revision+"\n"+oid {
		return newError(CodeOperationInProgress, ErrOperationInProgress, "Could not verify the unfinished update.", "")
	}
	failure := newError(CodeGitCommand, ErrGitCommand, "Could not finish the update.", "")
	if paths.Stdout != "" {
		r.ConflictingFiles = strings.Split(strings.TrimSuffix(paths.Stdout, "\x00"), "\x00")
		failure = newError(CodeSyncConflict, ErrSyncConflict, "Your changes conflict with online changes.", "")
	}
	if _, err := c.runGit(ctx, dir, "merge", "--abort"); err != nil {
		return failure
	}
	s, err := c.Snapshot(ctx, dir)
	if err == nil && s.Branch == before.Branch && s.Origin == before.Origin && s.Revision == before.Revision && s.RequireWorkingBranch(true) == nil {
		r.MergeAborted = true
		r.Recovery = "Your saved work is intact. Reconcile the changes with the other editor before syncing again."
	}
	return failure
}
