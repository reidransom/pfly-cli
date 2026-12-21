package gitx

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
)

const (
	DefaultRemote  = "origin"
	FallbackRemote = "pfly"
)

func validateRemote(remote string) error {
	if remote != DefaultRemote && remote != FallbackRemote {
		return newError(CodePushDestination, ErrPushDestination, "Use origin or pfly as the website remote.", "")
	}
	return nil
}

// ResolveRemote keeps unmanaged checkouts on origin. A managed checkout must
// have exactly one remote with the asserted effective fetch and push URL.
func (c *Client) ResolveRemote(ctx context.Context, dir, repository string) (string, error) {
	if repository == "" {
		return DefaultRemote, nil
	}
	remote, _, err := c.matchingRemote(ctx, dir, sha256.Sum256([]byte(repository)))
	return remote, err
}

// Compare against the exact URL digest so the same check can be repeated on
// a snapshot without retaining credentials or trusting a normalized URL.
func (c *Client) matchingRemote(ctx context.Context, dir string, digest [sha256.Size]byte) (string, string, error) {
	var selected, destination string
	for _, remote := range []string{DefaultRemote, FallbackRemote} {
		url, err := c.pushDestination(ctx, dir, remote)
		if errors.Is(err, ErrNoOrigin) || errors.Is(err, ErrPushDestination) {
			continue
		}
		if err != nil {
			return "", "", err
		}
		if sha256.Sum256([]byte(url)) != digest {
			continue
		}
		if selected != "" {
			return "", "", newError(CodePushDestination, ErrPushDestination,
				"Both origin and pfly match PFLY_REPOSITORY. Configure only one remote for the website.", "")
		}
		selected, destination = remote, url
	}
	if selected == "" {
		return "", "", newError(CodePushDestination, errors.Join(ErrPushDestination, ErrNoMatchingRemote),
			"Configure origin or a pfly remote with matching HTTPS fetch and push URLs for PFLY_REPOSITORY in mise.toml.", "")
	}
	return selected, destination, nil
}

// PushDestination returns origin's effective destination.
func (c *Client) PushDestination(ctx context.Context, dir string) (string, error) {
	return c.pushDestination(ctx, dir, DefaultRemote)
}

// Compare effective URLs byte-for-byte after Git's insteadOf and pushInsteadOf
// rewrites. Never echo either URL in diagnostics.
func (c *Client) pushDestination(ctx context.Context, dir, remote string) (string, error) {
	fetch, err := c.execGit(ctx, dir, "remote", "get-url", "--all", remote)
	if err != nil {
		if fetch.ExitCode == 2 || strings.Contains(strings.ToLower(fetch.Stderr), "no such remote") {
			return "", newError(CodeNoOrigin, ErrNoOrigin, "Cannot read the "+remote+" repository.", "")
		}
		return "", newError(CodeGitCommand, ErrGitCommand, "Cannot inspect the "+remote+" repository.", "")
	}
	push, err := c.execGit(ctx, dir, "remote", "get-url", "--push", "--all", remote)
	if err != nil {
		return "", newError(CodeGitCommand, ErrGitCommand, "Cannot inspect the "+remote+" push URL.", "")
	}
	dest := strings.TrimSuffix(fetch.Stdout, "\n")
	if dest == "" || strings.ContainsAny(dest, "\r\n") || push.Stdout != fetch.Stdout {
		return "", newError(CodePushDestination, ErrPushDestination, "Configure a single matching fetch and push URL for "+remote+".", "")
	}
	return dest, nil
}

// VerifyDestination checks both effective URLs against the original checkout.
// A managed remote must still be the unique match under its original name.
func (c *Client) VerifyDestination(ctx context.Context, dir string, expected Snapshot) (string, error) {
	if err := validateRemote(expected.Remote); err != nil {
		return "", err
	}
	if expected.managed {
		remote, dest, err := c.matchingRemote(ctx, dir, expected.originDigest)
		if errors.Is(err, ErrPushDestination) || err == nil && remote != expected.Remote {
			return "", workspaceChanged()
		}
		return dest, err
	}
	dest, err := c.pushDestination(ctx, dir, expected.Remote)
	if err != nil {
		return "", err
	}
	if sha256.Sum256([]byte(dest)) != expected.originDigest {
		return "", workspaceChanged()
	}
	return dest, nil
}

// Unmanaged sync can fetch from origin even if pushes use another URL.
func (c *Client) verifyManagedDestination(ctx context.Context, dir string, expected Snapshot) error {
	if !expected.managed {
		return nil
	}
	_, err := c.VerifyDestination(ctx, dir, expected)
	return err
}
