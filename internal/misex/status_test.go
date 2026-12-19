package misex

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/execx"
)

func TestStatusTaskRejectsUnsafeResults(t *testing.T) {
	root := managedRoot(t)
	contract, err := ReadContract(root)
	if err != nil {
		t.Fatal(err)
	}
	opts := RemoteStatusOptions{Contract: contract, Origin: "https://r2ware.dev", Site: "test", Token: "private-value"}
	const valid = `{"shared_preview":null,"live_website":{"branch":"main","url":"https://live.test","deployed":false}}`
	for name, res := range map[string]execx.Result{
		"truncated":              {Stdout: valid, StdoutTruncated: true},
		"incomplete diagnostics": {Stdout: valid, Stderr: "private-", StderrTruncated: true},
		"oversize":               {Stdout: valid + strings.Repeat(" ", statusOutputLimit)},
		"trailing":               {Stdout: valid + "{}"},
		"duplicate":              {Stdout: strings.Replace(valid, `"deployed"`, `"deployed":true,"deployed"`, 1)},
		"alias":                  {Stdout: strings.Replace(valid, `"url"`, `"URL"`, 1)},
		"credentials":            {Stdout: strings.Replace(valid, "live.test", "private-value.test", 1)},
		"escaped secret":         {Stdout: strings.Replace(valid, "live.test", `private-\u0076alue.test`, 1)},
		"non-HTTPS":              {Stdout: strings.Replace(valid, "https:", "http:", 1)},
		"unrequested evidence":   {Stdout: strings.Replace(valid, `"shared_preview"`, `"outcome":null,"shared_preview"`, 1)},
		"exit":                   {Stdout: valid, Stderr: "warning: private-value", ExitCode: 1},
	} {
		t.Run(name, func(t *testing.T) {
			runner := &fakeRunner{fn: func(_ context.Context, spec execx.Spec) (execx.Result, error) {
				if spec.CaptureLimit != statusOutputLimit || strings.Contains(strings.Join(spec.Args, " "), opts.Token) {
					t.Fatal("expected bounded output and credentials outside argv")
				}
				return res, nil
			}}
			got, err := New(Options{Runner: runner}).RunRemoteStatus(t.Context(), root, DefaultTaskTimeout, opts)
			if !errors.Is(err, ErrStatusFailed) || got.LiveWebsite != nil || strings.Contains(err.Error(), "private-") {
				t.Fatalf("unexpected status or diagnostics: %+v %v", got, err)
			}
		})
	}
}

func TestStatusEvidenceIdentity(t *testing.T) {
	const id = "57029a27-9062-4436-ba71-4b11620c18a8"
	const op = "19ca5a12-9c0f-4d26-b630-3352865b17b9"
	const pending = `{"upload_id":"` + id + `","branch":"design","operation_id":"` + op + `","state":"activating","result":"unknown"}`
	for _, raw := range []string{
		strings.Replace(pending, op, id, 1),
		strings.Replace(pending, op, "invalid", 1),
		strings.Replace(pending, "unknown", "succeeded", 1),
		strings.Replace(pending, "upload_id", "deploy_id", 1),
		strings.Replace(pending, "design", "wrong/branch", 1),
		strings.Replace(pending, `"branch"`, `"manifest_id":"extra","branch"`, 1),
	} {
		if parseUploadOutcome([]byte(raw), id) != nil {
			t.Fatalf("accepted unverified outcome: %s", raw)
		}
	}
	o := parseUploadOutcome([]byte(pending), id)
	if o == nil || o.Result != "unknown" || o.OperationID == nil || *o.OperationID != op || o.Branch != "design" {
		t.Fatalf("lost original pending evidence: %+v", o)
	}
}
