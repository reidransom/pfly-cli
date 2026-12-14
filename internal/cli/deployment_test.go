package cli

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
	"github.com/reidransom/pfly-cli/internal/output"
)

const statusRecovery = "Run pfly status to check the website before trying again."

func TestDeploymentFailure(t *testing.T) {
	failed := &misex.Error{Code: misex.CodeDeployFailed, Err: misex.ErrDeployFailed, Message: "The deployment task failed.", Details: "password=secret-example"}
	unverified := func(cause error, message string) *misex.Error {
		return &misex.Error{Code: misex.CodeDeployUnverified, Err: errors.Join(misex.ErrDeployUnverified, cause), Message: message}
	}
	for _, tc := range []struct {
		cause          *misex.Error
		share, publish string
	}{
		{failed, "Could not update your Shared Preview.", "Could not publish your Live Website."},
		{unverified(context.DeadlineExceeded, "Deployment timed out after 1m."), "Updating your Shared Preview timed out.", "Publishing your Live Website timed out."},
		{unverified(context.Canceled, "Deployment was interrupted."), "Updating your Shared Preview was interrupted.", "Publishing your Live Website was interrupted."},
		{unverified(nil, "The deployment task did not return one JSON object."), "Could not confirm whether your Shared Preview was updated.", "Could not confirm whether your Live Website was published."},
	} {
		for command, message := range map[string]string{"share": tc.share, "publish": tc.publish} {
			r := newDeploymentReport()
			r.Push = gitx.PushUpdated
			r.recordDeploy(misex.DeployResult{URL: "https://unverified.example.org"}, tc.cause)
			for _, verbose := range []bool{false, true} {
				var out, diag bytes.Buffer
				p := output.New(output.Options{Stdout: &out, Stderr: &diag, Verbose: verbose})
				err := r.render(p, command, tc.cause)
				want := "Error: " + message + "\n"
				if verbose {
					want += tc.cause.Message + "\n"
					if tc.cause == failed {
						want += "password=[REDACTED]\n"
					}
				}
				if err == nil || out.String() != "✓ Saved your changes online.\n" || diag.String() != want+statusRecovery+"\n" {
					t.Errorf("%s verbose=%t: stdout %q, stderr %q", command, verbose, out, diag)
				}
			}
		}
	}
}

func TestHostingNotStarted(t *testing.T) {
	for command, notice := range map[string]string{"share": "Shared Preview update did not start.", "publish": "Live Website publication did not start."} {
		for _, push := range []string{gitx.PushNotAttempted, gitx.PushUpdated, gitx.PushRejected} {
			r := newDeploymentReport()
			r.Push, r.Recovery = push, "Run pfly sync and review your working version."
			var out, diag bytes.Buffer
			err := r.render(output.New(output.Options{Stdout: &out, Stderr: &diag}), command, NewError(gitx.CodeSyncRequired, ""))
			want := "Error: Online changes need your review.\n" + r.Recovery + "\n"
			if push != gitx.PushNotAttempted {
				want = notice + "\n" + want
			}
			if err == nil || diag.String() != want {
				t.Errorf("%s push=%s: stderr %q, want %q", command, push, diag, want)
			}
		}
	}
}
