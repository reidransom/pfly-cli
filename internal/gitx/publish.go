package gitx

import "context"

// PublishCheckout records enough state to return to the source even when
// switching or advancing main only partly succeeds. The caller holds LockWriter.
type PublishCheckout struct {
	Live Snapshot

	source Snapshot
	owned  string // Last main OID written by this operation, if any.
}

// SwitchForPublish checks out the reviewed local main (or creates it at the
// remote base) and fast-forwards to the exact approved revision. Always pass
// the returned checkout to RestorePublish, including on error.
func (c *Client) SwitchForPublish(ctx context.Context, dir string, source Snapshot, base string) (PublishCheckout, error) {
	p := PublishCheckout{source: source}
	if err := source.RequireWorkingBranch(true); err != nil {
		return p, err
	}
	if err := c.CheckMainAvailable(ctx, dir); err != nil {
		return p, err
	}
	current, err := c.checkWorkspace(ctx, dir, source, true)
	if err != nil {
		return p, err
	}
	if !validOID(base) || current.OriginMain != base || current.LocalMain != source.LocalMain {
		return p, workspaceChanged()
	}

	start := source.LocalMain
	args := []string{"switch", "--no-guess", "--no-overwrite-ignore", "--no-recurse-submodules"}
	if start == "" {
		start = base
		args = append(args, "--no-track", "-c", DefaultLiveBranch, start)
	} else {
		args = append(args, DefaultLiveBranch)
	}
	p.Live = Snapshot{
		Branch: DefaultLiveBranch, Revision: start, Remote: source.Remote,
		Origin: source.Origin, originDigest: source.originDigest, managed: source.managed, gitDir: source.gitDir,
	}
	if _, err := c.runGit(ctx, dir, args...); err != nil {
		return p, err
	}
	if source.LocalMain == "" {
		p.owned = start
	}
	if start != source.Revision {
		if _, err := c.checkWorkspace(ctx, dir, p.Live, true); err != nil {
			return p, err
		}
		if _, err := c.runGit(ctx, dir, "-c", "branch.main.mergeOptions=", "merge",
			"--ff-only", "--no-autostash", "--no-squash", "--no-overwrite-ignore", source.Revision); err != nil {
			return p, err
		}
		p.owned = source.Revision
	}
	p.Live.Revision = source.Revision
	live, err := c.checkWorkspace(ctx, dir, p.Live, true)
	if err != nil {
		return p, err
	}
	if live.LocalMain != source.Revision || live.OriginMain != base || !c.sourceUnchanged(ctx, dir, source) {
		return p, workspaceChanged()
	}
	p.Live = live
	return p, nil
}

func (c *Client) sourceUnchanged(ctx context.Context, dir string, source Snapshot) bool {
	oid, err := c.revParse(ctx, dir, "refs/heads/"+source.Branch)
	return err == nil && oid == source.Revision
}

// RestorePublish switches away before undoing any owned ref update. An
// unexpected checkout, unfinished operation or edit requires manual recovery.
func (c *Client) RestorePublish(ctx context.Context, dir string, p PublishCheckout, undo bool) (string, error) {
	s, err := c.resnapshot(ctx, dir, p.source)
	if err != nil {
		return s.Branch, err
	}
	if s.Branch == DefaultLiveBranch {
		if err := s.RequireWorkingBranch(true); err != nil {
			return s.Branch, err
		}
		// An interrupted fast-forward may have reached the reviewed tip
		// without returning success. Leave that ref alone and switch back.
		if p.Live.Branch != DefaultLiveBranch || !s.sameRemote(p.source) ||
			(s.Revision != p.Live.Revision && s.Revision != p.source.Revision) || !c.sourceUnchanged(ctx, dir, p.source) {
			return s.Branch, workspaceChanged()
		}
		_, switchErr := c.runGit(ctx, dir, "switch", "--no-guess", "--no-overwrite-ignore", "--no-recurse-submodules", p.source.Branch)
		s, err = c.resnapshot(ctx, dir, p.source)
		if err != nil {
			return s.Branch, err
		}
		if switchErr != nil {
			return s.Branch, switchErr
		}
	}
	if s.Branch != p.source.Branch || s.Revision != p.source.Revision || !s.sameRemote(p.source) {
		return s.Branch, workspaceChanged()
	}
	if err := s.RequireWorkingBranch(true); err != nil {
		return s.Branch, err
	}
	if !undo || p.owned == "" {
		return s.Branch, nil
	}
	if err := c.CheckMainAvailable(ctx, dir); err != nil {
		return s.Branch, err
	}
	// Git checks the expected old value while holding its ref lock.
	if p.source.LocalMain == "" {
		_, err = c.runGit(ctx, dir, "update-ref", "--no-deref", "-d", "refs/heads/main", p.owned)
	} else {
		_, err = c.runGit(ctx, dir, "update-ref", "--no-deref", "refs/heads/main", p.source.LocalMain, p.owned)
	}
	return s.Branch, err
}
