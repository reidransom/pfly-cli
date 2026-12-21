package gitx

import (
	"context"
	"encoding/hex"
	"slices"
	"strings"
)

func trackingRef(remote, branch string) string {
	return "refs/remotes/" + remote + "/" + branch
}

// RemoteHead reads the exact advertised origin branch without fetching.
func (c *Client) RemoteHead(ctx context.Context, repoDir, branch string) (oid string, exists bool, err error) {
	return c.RemoteHeadFor(ctx, repoDir, DefaultRemote, branch)
}

// RemoteHeadFor treats only ls-remote's no-match status as an absent head.
func (c *Client) RemoteHeadFor(ctx context.Context, repoDir, remote, branch string) (oid string, exists bool, err error) {
	ref := "refs/heads/" + branch
	refs, err := c.advertised(ctx, repoDir, remote, false, ref)
	oid, exists = refs[ref]
	return oid, exists, err
}

// advertised uses one parser for both the doctor probe and multi-ref reads.
// When requested, check the live default even if the cached remote HEAD is stale.
func (c *Client) advertised(ctx context.Context, dir, remote string, checkDefault bool, refs ...string) (map[string]string, error) {
	if _, err := c.RemoteURL(ctx, dir, remote); err != nil {
		return nil, err
	}
	args := []string{"ls-remote", "--exit-code", "--heads", remote}
	if checkDefault {
		args = []string{"ls-remote", "--exit-code", "--symref", remote, "HEAD"}
	}
	args = append(args, refs...)
	res, err := c.execGit(ctx, dir, args...)
	if err != nil {
		if res.ExitCode == 2 {
			return nil, nil
		}
		return nil, newError(CodeGitCommand, ErrGitCommand, "Cannot inspect branches on "+remote+". Check the connection and repository access.", "")
	}
	tips := make(map[string]string)
	for line := range strings.Lines(res.Stdout) {
		oid, ref, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		if checkDefault && ref == "HEAD" && strings.HasPrefix(oid, "ref: ") {
			if oid != "ref: refs/heads/main" {
				return nil, defaultMismatch(remote)
			}
			continue
		}
		if !validOID(oid) || tips[ref] != "" || !(checkDefault && ref == "HEAD") && !slices.Contains(refs, ref) {
			return nil, newError(CodeGitCommand, ErrGitCommand, "Invalid branch response from "+remote+".", "")
		}
		tips[ref] = oid
	}
	if len(tips) == 0 {
		return nil, newError(CodeGitCommand, ErrGitCommand, "Invalid branch response from "+remote+".", "")
	}
	return tips, nil
}

func validOID(oid string) bool {
	if len(oid) != 40 && len(oid) != 64 {
		return false
	}
	_, err := hex.DecodeString(oid)
	return err == nil && strings.Trim(oid, "0") != ""
}

// RemoteHeads holds fresh OIDs. Working is empty if that branch is absent.
type RemoteHeads struct {
	Main, Working string
}

func (c *Client) remoteHeads(ctx context.Context, dir, remote, branch string) (RemoteHeads, error) {
	refs := []string{"refs/heads/main"}
	if branch != DefaultLiveBranch {
		if err := ValidateBranchName(branch); err != nil {
			return RemoteHeads{}, err
		}
		refs = append(refs, "refs/heads/"+branch)
	}
	tips, err := c.advertised(ctx, dir, remote, true, refs...)
	if err != nil {
		return RemoteHeads{}, err
	}
	if tips["refs/heads/main"] == "" {
		return RemoteHeads{}, newError(CodeRemoteMainMissing, ErrRemoteMainMissing, "Ask the developer to push the website to main on "+remote+".", "")
	}
	return RemoteHeads{Main: tips["refs/heads/main"], Working: tips["refs/heads/"+branch]}, nil
}

// Fetch refreshes the requested tracking refs on origin.
func (c *Client) Fetch(ctx context.Context, dir, branch string) (RemoteHeads, error) {
	return c.FetchFor(ctx, dir, Snapshot{Remote: DefaultRemote}, branch)
}

// FetchFor refreshes only the requested tracking refs. A stale tracking ref
// left behind after a remote deletion must never be used for integration.
func (c *Client) FetchFor(ctx context.Context, dir string, expected Snapshot, branch string) (RemoteHeads, error) {
	if err := c.verifyManagedDestination(ctx, dir, expected); err != nil {
		return RemoteHeads{}, err
	}
	remote := expected.Remote
	heads, err := c.remoteHeads(ctx, dir, remote, branch)
	if err != nil {
		return RemoteHeads{}, err
	}
	// The advertised heads lookup may have run a credential helper.
	if err := c.verifyManagedDestination(ctx, dir, expected); err != nil {
		return RemoteHeads{}, err
	}
	args := []string{"-c", "remote." + remote + ".mirror=false", "fetch", "--atomic", "--no-prune", "--no-tags", "--no-recurse-submodules",
		"--no-write-fetch-head", "--refmap=", remote, "refs/heads/main:" + trackingRef(remote, DefaultLiveBranch)}
	if branch != DefaultLiveBranch && heads.Working != "" {
		args = append(args, "refs/heads/"+branch+":"+trackingRef(remote, branch))
	}
	if _, err := c.execGit(ctx, dir, args...); err != nil {
		return RemoteHeads{}, newError(CodeGitCommand, ErrGitCommand, "Could not fetch the latest revisions from "+remote+".", "")
	}
	for name, oid := range map[string]string{DefaultLiveBranch: heads.Main, branch: heads.Working} {
		if oid == "" {
			continue
		}
		got, err := c.revParse(ctx, dir, trackingRef(remote, name))
		if err != nil {
			return RemoteHeads{}, err
		}
		if got != oid {
			return RemoteHeads{}, newError(CodeWorkspaceChanged, ErrWorkspaceChanged, "The shared revision changed during the fetch. Try again.", "")
		}
	}
	return heads, nil
}
