package gitx

import (
	"context"
	"encoding/hex"
	"strings"
)

// RemoteHead reads the exact advertised origin branch without fetching. Only
// ls-remote's no-match status means the requested head is absent.
func (c *Client) RemoteHead(ctx context.Context, repoDir, branch string) (oid string, exists bool, err error) {
	if _, err := c.OriginURL(ctx, repoDir); err != nil {
		return "", false, err
	}
	ref := "refs/heads/" + branch
	res, err := c.execGit(ctx, repoDir, "ls-remote", "--exit-code", "--heads", "origin", ref)
	if err != nil {
		if res.ExitCode == 2 {
			return "", false, nil
		}
		return "", false, classifyGitError("inspect origin branch", res, err)
	}
	oid, name, ok := strings.Cut(strings.TrimSuffix(res.Stdout, "\n"), "\t")
	if !ok || name != ref || !validOID(oid) {
		return "", false, newError(CodeGitCommand, ErrGitCommand, "Invalid branch response from origin.", "")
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
