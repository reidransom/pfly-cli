package gitx

import (
	"context"
	"encoding/hex"
	"slices"
	"strings"
)

// RemoteHead reads the exact advertised origin branch without fetching. Only
// ls-remote's no-match status means the requested head is absent.
func (c *Client) RemoteHead(ctx context.Context, repoDir, branch string) (oid string, exists bool, err error) {
	ref := "refs/heads/" + branch
	refs, err := c.advertised(ctx, repoDir, false, ref)
	oid, exists = refs[ref]
	return oid, exists, err
}

// advertised uses one parser for both the doctor probe and multi-ref reads.
// When requested, check the live default even if the cached origin/HEAD is stale.
func (c *Client) advertised(ctx context.Context, dir string, checkDefault bool, refs ...string) (map[string]string, error) {
	if _, err := c.OriginURL(ctx, dir); err != nil {
		return nil, err
	}
	args := []string{"ls-remote", "--exit-code", "--heads", "origin"}
	if checkDefault {
		args = []string{"ls-remote", "--exit-code", "--symref", "origin", "HEAD"}
	}
	args = append(args, refs...)
	res, err := c.execGit(ctx, dir, args...)
	if err != nil {
		if res.ExitCode == 2 {
			return nil, nil
		}
		return nil, newError(CodeGitCommand, ErrGitCommand, "Cannot inspect branches on origin. Check the connection and repository access.", "")
	}
	tips := make(map[string]string)
	for line := range strings.Lines(res.Stdout) {
		oid, ref, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		if checkDefault && ref == "HEAD" && strings.HasPrefix(oid, "ref: ") {
			if oid != "ref: refs/heads/main" {
				return nil, defaultMismatch()
			}
			continue
		}
		if !validOID(oid) || tips[ref] != "" || !(checkDefault && ref == "HEAD") && !slices.Contains(refs, ref) {
			return nil, newError(CodeGitCommand, ErrGitCommand, "Invalid branch response from origin.", "")
		}
		tips[ref] = oid
	}
	if len(tips) == 0 {
		return nil, newError(CodeGitCommand, ErrGitCommand, "Invalid branch response from origin.", "")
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

func (c *Client) remoteHeads(ctx context.Context, dir, branch string) (RemoteHeads, error) {
	refs := []string{"refs/heads/main"}
	if branch != DefaultLiveBranch {
		if err := ValidateBranchName(branch); err != nil {
			return RemoteHeads{}, err
		}
		refs = append(refs, "refs/heads/"+branch)
	}
	tips, err := c.advertised(ctx, dir, true, refs...)
	if err != nil {
		return RemoteHeads{}, err
	}
	if tips["refs/heads/main"] == "" {
		return RemoteHeads{}, newError(CodeRemoteMainMissing, ErrRemoteMainMissing, "Ask the developer to push the website to main on origin.", "")
	}
	return RemoteHeads{Main: tips["refs/heads/main"], Working: tips["refs/heads/"+branch]}, nil
}

// Fetch refreshes only the requested tracking refs. A stale origin/<branch>
// left behind after a remote deletion must never be used for integration.
func (c *Client) Fetch(ctx context.Context, dir, branch string) (RemoteHeads, error) {
	heads, err := c.remoteHeads(ctx, dir, branch)
	if err != nil {
		return RemoteHeads{}, err
	}
	args := []string{"fetch", "--atomic", "--no-prune", "--no-tags", "--no-recurse-submodules",
		"--no-write-fetch-head", "--refmap=", "origin", "refs/heads/main:refs/remotes/origin/main"}
	if branch != DefaultLiveBranch && heads.Working != "" {
		args = append(args, "refs/heads/"+branch+":refs/remotes/origin/"+branch)
	}
	if _, err := c.execGit(ctx, dir, args...); err != nil {
		return RemoteHeads{}, newError(CodeGitCommand, ErrGitCommand, "Could not fetch the latest revisions from origin.", "")
	}
	for name, oid := range map[string]string{DefaultLiveBranch: heads.Main, branch: heads.Working} {
		if oid == "" {
			continue
		}
		got, err := c.revParse(ctx, dir, "refs/remotes/origin/"+name)
		if err != nil {
			return RemoteHeads{}, err
		}
		if got != oid {
			return RemoteHeads{}, newError(CodeWorkspaceChanged, ErrWorkspaceChanged, "The shared revision changed during the fetch. Try again.", "")
		}
	}
	return heads, nil
}
