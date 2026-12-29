package gitx

import (
	"context"
	"strings"

	"github.com/reidransom/pfly-cli/internal/execx"
)

const (
	PushNotAttempted = "not_attempted"
	PushUpdated      = "updated"
	PushUpToDate     = "up_to_date"
	PushRejected     = "rejected"
	PushUnknown      = "unknown"
)

// SyncCheckout proves the captured checkout is online before a hosted build.
// Detached HEAD never writes a ref. Attached pushes use the exact captured
// object and destination ref, without setting or changing any upstream.
func (c *Client) SyncCheckout(ctx context.Context, dir string, expected Snapshot) (string, error) {
	if expected.Branch == "" {
		return PushNotAttempted, c.VerifyCheckout(ctx, dir, expected)
	}
	if err := c.VerifyLocal(ctx, dir, expected); err != nil {
		return PushNotAttempted, err
	}
	tip, _, err := c.RemoteHeadFor(ctx, dir, expected.Remote, expected.Branch)
	if err != nil {
		return PushNotAttempted, err
	}
	if tip == expected.Revision {
		if err := c.VerifyLocal(ctx, dir, expected); err != nil {
			return PushNotAttempted, err
		}
		return PushUpToDate, nil
	}
	if err := c.checkTrackingRefs(ctx, dir, expected.Remote); err != nil {
		return PushNotAttempted, err
	}
	// The advertisement may have invoked a credential helper.
	if err := c.VerifyLocal(ctx, dir, expected); err != nil {
		return PushNotAttempted, err
	}
	refspec := expected.Revision + ":refs/heads/" + expected.Branch
	res, err := c.runner.Run(ctx, execx.Spec{
		Name: c.gitPath, Dir: dir, Env: c.env,
		ExtraEnv: []string{"LC_ALL=C", "GIT_NO_REPLACE_OBJECTS=1"},
		Args: []string{"-c", "remote." + expected.Remote + ".mirror=false", "push", "--porcelain", "--no-follow-tags",
			"--recurse-submodules=no", expected.Remote, refspec},
	})
	state, err := pushOutcome(refspec, res, err)
	if err != nil {
		return state, err
	}
	if err := c.VerifyCheckout(ctx, dir, expected); err != nil {
		return PushUnknown, err
	}
	return state, nil
}

// VerifyCheckout rechecks both local identity and fresh remote proof without
// pushing or updating tracking refs. Reuse it immediately before selection.
func (c *Client) VerifyCheckout(ctx context.Context, dir string, expected Snapshot) error {
	if err := c.VerifyLocal(ctx, dir, expected); err != nil {
		return err
	}
	if expected.Branch == "" {
		if err := c.verifyReachable(ctx, dir, expected); err != nil {
			return err
		}
	} else {
		tip, _, err := c.RemoteHeadFor(ctx, dir, expected.Remote, expected.Branch)
		if err != nil {
			return err
		}
		if tip != expected.Revision {
			return newError(CodeSyncRequired, ErrSyncRequired, "The online revision changed. Sync and review your website again.", "")
		}
	}
	return c.VerifyLocal(ctx, dir, expected)
}

// Even an explicit push refspec lets Git update local refs according to the
// remote's fetch mappings. A copied origin mapping would overwrite forge refs.
func (c *Client) checkTrackingRefs(ctx context.Context, dir, remote string) error {
	res, err := c.execGit(ctx, dir, "config", "--null", "--get-all", "remote."+remote+".fetch")
	if err != nil && res.ExitCode != 1 {
		return newError(CodeGitCommand, ErrGitCommand, "Cannot inspect the "+remote+" fetch mappings.", "")
	}
	for mapping := range strings.SplitSeq(res.Stdout, "\x00") {
		src, dst, _ := strings.Cut(strings.TrimPrefix(mapping, "+"), ":")
		branch, head := strings.CutPrefix(src, "refs/heads/")
		if dst != "" && (!head || dst != trackingRef(remote, branch)) {
			return newError(CodePushDestination, ErrPushDestination,
				"Configure remote."+remote+".fetch to update only "+trackingRef(remote, "*")+".", "")
		}
	}
	return nil
}

func pushOutcome(refspec string, res execx.Result, runErr error) (string, error) {
	unknown := newError(CodePushUnknown, ErrPushUnknown, "Could not verify the push. Check the shared revision before trying again.", "")
	var flag, summary string
	for line := range strings.Lines(res.Stdout) {
		f, rest, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		ref, message, ok := strings.Cut(rest, "\t")
		if flag != "" || !ok || len(f) != 1 || ref != refspec {
			return PushUnknown, unknown
		}
		flag, summary = f, strings.ToLower(message)
	}
	if runErr == nil && res.ExitCode == 0 {
		switch flag {
		case "*", " ":
			return PushUpdated, nil
		case "=":
			return PushUpToDate, nil
		}
	}
	if flag == "!" && strings.HasPrefix(summary, "[remote failure]") {
		return PushUnknown, unknown
	}
	if flag == "!" && (strings.Contains(summary, "non-fast-forward") || strings.Contains(summary, "fetch first")) {
		return PushRejected, newError(CodeSyncRequired, ErrSyncRequired, "The shared version changed. Run pfly sync before trying again.", "")
	}
	if flag == "!" || (flag == "" && res.ExitCode > 0) {
		detail := summary + "\n" + strings.ToLower(res.Stderr)
		for _, phrase := range []string{"denied", "not authorized", "not permitted", "forbidden", "insufficient scope", "authentication failed", "error: 403", "error: 401"} {
			if strings.Contains(detail, phrase) {
				return PushRejected, newError(CodeAccessDenied, ErrAccessDenied, "You do not have permission to push this branch.", "")
			}
		}
		if flag == "!" {
			return PushRejected, newError(CodePushRejected, ErrPushRejected, "The remote rejected the push.", "")
		}
	}
	return PushUnknown, unknown
}
