package gitx

import (
	"context"
	"slices"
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

// Push sends only the expected checked-out commit to the same branch on the selected remote.
// A caller publishing main must have confirmed the plan and switched to main.
// A tracking failure after a successful push preserves the push outcome.
func (c *Client) Push(ctx context.Context, dir string, expected Snapshot, track bool) (string, error) {
	return c.push(ctx, dir, expected, track, "", "")
}

// PushPublication confines a one-time approval to the reviewed live push.
// Other providers and full publish sessions need no additional header.
func (c *Client) PushPublication(ctx context.Context, dir string, expected Snapshot, repository, intent string) (string, error) {
	if expected.Branch != DefaultLiveBranch || repository == "" {
		return PushNotAttempted, workspaceChanged()
	}
	return c.push(ctx, dir, expected, false, repository, intent)
}

func (c *Client) push(ctx context.Context, dir string, expected Snapshot, track bool, repository, intent string) (string, error) {
	if err := expected.RequireWorkingBranch(true); err != nil {
		return PushNotAttempted, err
	}
	dest, err := c.VerifyDestination(ctx, dir, expected)
	if err != nil {
		return PushNotAttempted, err
	}
	if repository != "" && dest != repository {
		return PushNotAttempted, workspaceChanged()
	}
	heads, err := c.remoteHeads(ctx, dir, expected.Remote, expected.Branch)
	if err != nil {
		return PushNotAttempted, err
	}
	if expected.Branch == DefaultLiveBranch && heads.Main != expected.OriginMain {
		return PushNotAttempted, newError(CodeWorkspaceChanged, ErrWorkspaceChanged, "The live revision changed before the push. Review the new revision.", "")
	}
	if expected.Remote == FallbackRemote {
		if err := c.checkTrackingRefs(ctx, dir, expected.Remote); err != nil {
			return PushNotAttempted, err
		}
	}
	if _, err := c.checkWorkspace(ctx, dir, expected, true); err != nil {
		return PushNotAttempted, err
	}
	refspec := expected.Revision + ":refs/heads/" + expected.Branch
	spec := execx.Spec{
		Name: c.gitPath, Dir: dir, Env: c.env, ExtraEnv: []string{"LC_ALL=C"},
		Args: []string{"-c", "remote." + expected.Remote + ".mirror=false", "push", "--porcelain", "--no-follow-tags",
			"--recurse-submodules=no", expected.Remote, refspec},
	}
	if intent != "" {
		// Keep the value out of argv, config files, redirects and Git traces.
		spec.Env = slices.DeleteFunc(slices.Clone(c.env), func(entry string) bool {
			return strings.HasPrefix(entry, "GIT_TRACE") || strings.HasPrefix(entry, "GIT_CURL_VERBOSE=")
		})
		spec.ExtraEnv = append(spec.ExtraEnv, "PFLY_GIT_HEADER=X-R2ware-Publish-Intent: "+intent)
		spec.Args = append([]string{
			"--config-env=http." + repository + ".extraHeader=PFLY_GIT_HEADER",
			"-c", "http." + repository + ".followRedirects=false",
		}, spec.Args...)
	}
	res, err := c.runner.Run(ctx, spec)
	state, err := pushOutcome(refspec, res, err)
	if err != nil || !track {
		return state, err
	}
	if expected.Remote == FallbackRemote {
		// A configured upstream still belongs to the developer even when
		// its tracking ref has been pruned or has never been fetched.
		merge, err := c.execGit(ctx, dir, "config", "--get", "branch."+expected.Branch+".merge")
		if err == nil {
			return state, nil
		}
		if merge.ExitCode != 1 {
			return state, newError(CodeGitCommand, ErrGitCommand, "Cannot inspect the current upstream.", "")
		}
	}
	// --set-upstream on an OID refspec does not attach the local branch.
	_, err = c.runGit(ctx, dir, "branch", "--set-upstream-to="+trackingRef(expected.Remote, expected.Branch), expected.Branch)
	return state, err
}

// Even an explicit push refspec lets Git update local refs according to the
// remote's fetch mappings. A copied origin mapping would overwrite forge refs.
func (c *Client) checkTrackingRefs(ctx context.Context, dir, remote string) error {
	res, err := c.execGit(ctx, dir, "config", "--null", "--get-all", "remote."+remote+".fetch")
	if err != nil && res.ExitCode != 1 {
		return newError(CodeGitCommand, ErrGitCommand, "Cannot inspect the "+remote+" fetch mappings.", "")
	}
	for mapping := range strings.SplitSeq(res.Stdout, "\x00") {
		_, dst, _ := strings.Cut(mapping, ":")
		if dst != "" && !strings.HasPrefix(dst, trackingRef(remote, "")) {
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
