package gitx

import (
	"context"
	"encoding/hex"
	"strings"
)

func trackingRef(remote, branch string) string {
	return "refs/remotes/" + remote + "/" + branch
}

// RemoteHeadFor reads one exact advertised branch without consulting local
// refs. Only ls-remote's no-match status means the branch doesn't exist.
func (c *Client) RemoteHeadFor(ctx context.Context, dir, remote, branch string) (string, bool, error) {
	if _, err := c.RemoteURL(ctx, dir, remote); err != nil {
		return "", false, err
	}
	ref := "refs/heads/" + branch
	res, err := c.execGit(ctx, dir, "ls-remote", "--exit-code", "--heads", remote, ref)
	if err != nil {
		if res.ExitCode == 2 {
			return "", false, nil
		}
		return "", false, newError(CodeGitCommand, ErrGitCommand, "Cannot inspect branches on "+remote+". Check the connection and repository access.", "")
	}
	oid, name, _ := strings.Cut(strings.TrimSuffix(res.Stdout, "\n"), "\t")
	if !validOID(oid) || name != ref {
		return "", false, newError(CodeGitCommand, ErrGitCommand, "Invalid branch response from "+remote+".", "")
	}
	return oid, true, nil
}

func validOID(oid string) bool {
	if len(oid) != 40 && len(oid) != 64 {
		return false
	}
	_, err := hex.DecodeString(oid)
	return err == nil && strings.Trim(oid, "0") != ""
}

// fetchBranch refreshes only the matching tracking ref. Do not use stale
// cached history if the checked-out branch was deleted on the remote.
func (c *Client) fetchBranch(ctx context.Context, dir string, expected Snapshot) (string, error) {
	remote, branch := expected.Remote, expected.Branch
	tip, exists, err := c.RemoteHeadFor(ctx, dir, remote, branch)
	if err != nil {
		return "", err
	}
	if !exists {
		return "", newError(CodeRemoteBranchMissing, ErrRemoteBranchMissing,
			"No matching branch exists on the website remote.", remote+"/"+branch+" is missing. Check your branch with Git.")
	}
	if err := c.verifyManagedDestination(ctx, dir, expected); err != nil {
		return "", err
	}
	_, err = c.execGit(ctx, dir, "-c", "remote."+remote+".mirror=false", "fetch", "--atomic", "--no-prune", "--no-tags",
		"--no-recurse-submodules", "--no-write-fetch-head", "--refmap=", remote, "refs/heads/"+branch+":"+trackingRef(remote, branch))
	if err != nil {
		return "", newError(CodeGitCommand, ErrGitCommand, "Could not fetch the latest revision from "+remote+".", "")
	}
	return tip, nil
}
