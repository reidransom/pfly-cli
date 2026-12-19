package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

const (
	taskOrigin = "https://team.dev.r2ware.dev:8443"
	taskRepo   = "/git/example-1.git"
	taskOID    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	grantID    = "bf185fee-3ce4-4b63-b76f-bafd4963cb0c"
	uploadID   = "7ce8d243-dbad-4e16-85ba-4c0ff94527f9"
	taskReply  = `{"grant_id":"` + grantID + `","expires_at":1800000030,"token":"opaque-token"}`
)

func taskNow() time.Time { return time.Unix(1800000000, 900000000) }

func liveRequest() TaskRequest {
	return TaskRequest{
		Task: "deploy", RepositoryPath: taskRepo, Branch: "main", Revision: taskOID,
		Environment: "live", TargetURL: "https://live.example.org", IntentID: decisionID,
	}
}

func confirmation() TaskConfirmation {
	return TaskConfirmation{GrantID: grantID, UploadID: uploadID, RepositoryPath: taskRepo, Branch: "main", Revision: taskOID}
}

// Run a real subprocess in a temporary home. Record only synthetic requests,
// including every unexpected action, and fail if any diagnostics reach pFly.
func recordingTaskHelper(t *testing.T, body string) (*Manager, func() string) {
	t.Helper()
	home := t.TempDir()
	script := `#!/bin/sh
set -eu
printf '%s %s %s\n' "$#" "$*" "$(cat)" >> "$HOME/calls"
test "$R2WARE_GIT_NO_BROWSER" = 1
test -z "${PFLY_API_TOKEN-}${PFLY_GIT_HEADER-}${R2WARE_PUBLISH_INTENT-}${TAKEOFF_API_TOKEN-}${DASH_API_TOKEN-}"
` + body
	if err := os.WriteFile(filepath.Join(home, credentialHelperBinary), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	m := New(Options{
		Env: []string{"HOME=" + home, "PATH=" + home + ":/usr/bin:/bin", "R2WARE_GIT_NO_BROWSER=0",
			"PFLY_API_TOKEN=ambient", "PFLY_GIT_HEADER=ambient", "R2WARE_PUBLISH_INTENT=ambient",
			"TAKEOFF_API_TOKEN=ambient", "DASH_API_TOKEN=ambient"},
		Printer: output.New(output.Options{JSON: true, Verbose: true, Stdout: &out, Stderr: &diag}),
		Now:     taskNow,
	})
	t.Cleanup(func() {
		if out.Len() != 0 || diag.Len() != 0 {
			t.Error("printed private helper data")
		}
		if _, err := os.Stat(m.store.Path); !errors.Is(err, os.ErrNotExist) {
			t.Error("task exchange wrote account data")
		}
	})
	return m, func() string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(home, "calls"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}

func TestTaskHelperProtocol(t *testing.T) {
	m, calls := recordingTaskHelper(t, `
echo 'sensitive diagnostic' >&2
case "$1" in
  task-token) echo '`+taskReply+`' ;;
  confirm-task) exit 0 ;;
  *) exit 1 ;;
esac
`)
	status := TaskRequest{Task: "remote-status", RepositoryPath: taskRepo}
	inspect := status
	inspect.UploadID = uploadID
	preview := TaskRequest{Task: "deploy", RepositoryPath: taskRepo, Branch: "feature-1", Revision: strings.Repeat("a", 64), Environment: "preview"}
	publish := liveRequest()
	publish.IntentID = ""
	for _, req := range []TaskRequest{status, inspect, preview, publish, liveRequest()} {
		grant, err := m.TaskToken(t.Context(), taskOrigin, req)
		if err != nil || grant != (TaskGrant{GrantID: grantID, Token: "opaque-token", ExpiresAt: 1800000030}) {
			t.Fatalf("task grant for %s failed: %v", req.Task, err)
		}
		if data, err := json.Marshal(grant); err != nil || string(data) != "{}" {
			t.Error("task grant can be serialized into account or review data")
		}
	}
	if err := m.ConfirmTask(t.Context(), taskOrigin, confirmation()); err != nil {
		t.Fatal(err)
	}
	const issue = "3 task-token --json " + taskOrigin + " "
	const read = `{"task":"remote-status","repository_path":"/git/example-1.git"`
	const deploy = `{"task":"deploy","repository_path":"/git/example-1.git","branch":"`
	const live = deploy + `main","revision":"` + taskOID + `","environment":"live","target_url":"https://live.example.org"`
	expected := []string{
		issue + read + `}`,
		issue + read + `,"upload_id":"` + uploadID + `"}`,
		issue + deploy + `feature-1","revision":"` + preview.Revision + `","environment":"preview"}`,
		issue + live + `}`,
		issue + live + `,"intent_id":"` + decisionID + `"}`,
		"3 confirm-task --json " + taskOrigin + ` {"grant_id":"` + grantID + `","upload_id":"` + uploadID + `","repository_path":"/git/example-1.git","branch":"main","revision":"` + taskOID + `"}`,
	}
	if calls() != strings.Join(expected, "\n")+"\n" {
		t.Fatal("unexpected helper arguments, stdin or call count")
	}
}

func TestTaskHelperFailures(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		confirm    bool
		want       error
	}{
		{"signed out", `echo 'r2ware: not signed in' >&2; exit 1`, false, ErrTaskSignedOut},
		{"lost issuance", `echo 'r2ware: task exchange outcome unknown' >&2; exit 1`, false, ErrTaskUnknown},
		{"partial reply", `echo '{"token":"private"'`, false, ErrTaskUnknown},
		{"failed after reply", `echo '` + taskReply + `'; echo 'private diagnostic' >&2; exit 1`, false, ErrTaskUnknown},
		{"truncated reply", `echo '` + taskReply + `'; printf '%70000s' ''`, false, ErrTaskUnknown},
		{"confirmation denied", `echo 'r2ware: task exchange denied' >&2; exit 1`, true, ErrTaskDenied},
		{"lost confirmation", `echo 'r2ware: task exchange outcome unknown' >&2; exit 1`, true, ErrTaskUnknown},
		{"unexpected confirmation stdout", `echo '{}'`, true, ErrTaskUnknown},
		{"confirmation timeout", `exec sleep 20`, true, ErrTaskUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, calls := recordingTaskHelper(t, tc.body)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			var err error
			if tc.confirm {
				err = m.ConfirmTask(ctx, DefaultOrigin, confirmation())
			} else {
				req := liveRequest()
				if tc.want == ErrTaskSignedOut {
					req = TaskRequest{Task: "remote-status", RepositoryPath: taskRepo}
				}
				var grant TaskGrant
				grant, err = m.TaskToken(ctx, DefaultOrigin, req)
				if grant != (TaskGrant{}) {
					t.Fatal("received a partial grant on failure")
				}
			}
			if tc.name == "confirmation timeout" {
				if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, tc.want) {
					t.Fatalf("expected uncertain timeout, got %v", err)
				}
			} else if err != tc.want {
				t.Fatalf("expected a sanitized %v, got %v", tc.want, err)
			}
			if strings.Count(calls(), "\n") != 1 {
				t.Fatal("helper attempted to log in or replayed the exchange")
			}
		})
	}
}

func TestTaskHelperUnavailable(t *testing.T) {
	bs := &fakeBootstrapper{}
	r := newFakeRunner(nil, nil)
	m := New(Options{Runner: r, Bootstrapper: bs, Env: []string{"HOME=" + t.TempDir()}})
	if _, err := m.TaskToken(t.Context(), DefaultOrigin, TaskRequest{Task: "remote-status", RepositoryPath: taskRepo}); err != ErrTaskUnavailable {
		t.Fatalf("missing helper: %v", err)
	}
	if len(r.Calls()) != 0 || bs.baseCalls != 0 || len(bs.authHelperCalls) != 0 {
		t.Error("status tried to bootstrap or sign in")
	}
}

func TestTaskValidationBeforeHelper(t *testing.T) {
	r := newFakeRunner(map[string]string{credentialHelperBinary: "/bin/helper"}, nil)
	m := New(Options{Runner: r, Env: []string{"HOME=" + t.TempDir()}})
	for _, origin := range []string{
		"", "http://r2ware.dev", "ssh://r2ware.dev", "https://R2ware.dev", "HTTPS://r2ware.dev",
		"https://user@r2ware.dev", "https://user:pass@r2ware.dev", "https://r2ware.dev#",
		"https://r2ware.dev?", "https://r2ware.dev/", "https://r2ware.dev/git/example.git",
		"https://example.org", "https://evilr2ware.dev", "https://r2ware.dev.example.org",
		"https://.r2ware.dev", "https://a..r2ware.dev", "https://a_.r2ware.dev", "https://-a.r2ware.dev",
		"https://[r2ware.dev]", "https://[::1]", "https://r2ware.dev:", "https://r2ware.dev:443",
		"https://r2ware.dev:0", "https://r2ware.dev:01", "https://r2ware.dev:65536",
	} {
		if _, err := m.TaskToken(t.Context(), origin, liveRequest()); err != ErrInvalidOrigin {
			t.Errorf("accepted task-token origin %q", origin)
		}
		if err := m.ConfirmTask(t.Context(), origin, confirmation()); err != ErrInvalidOrigin {
			t.Errorf("accepted confirm-task origin %q", origin)
		}
	}
	for _, repo := range []string{
		"", "git/site.git", "/git/site", "/git/Site.git", "/git/-site.git", "/git/site.git/",
		"/git/a.b.git", "/git/a/b.git", "/git/../site.git", "/git/%73ite.git", DefaultOrigin + taskRepo,
		"/git/" + strings.Repeat("a", 65) + ".git",
	} {
		req := TaskRequest{Task: "remote-status", RepositoryPath: repo}
		if _, err := m.TaskToken(t.Context(), DefaultOrigin, req); err != errTaskRequest {
			t.Errorf("accepted repository %q", repo)
		}
	}
	for _, target := range []string{
		"", "http://example.org", "https://user@example.org", "https://example.org/path",
		"https://example.org?", "https://example.org#", "https://example.org:70000", "https://EXAMPLE.org",
	} {
		req := liveRequest()
		req.TargetURL = target
		if _, err := m.TaskToken(t.Context(), DefaultOrigin, req); err != errTaskRequest {
			t.Errorf("accepted live target %q", target)
		}
	}
	status := TaskRequest{Task: "remote-status", RepositoryPath: taskRepo}
	preview := TaskRequest{Task: "deploy", RepositoryPath: taskRepo, Branch: "preview", Revision: taskOID, Environment: "preview"}
	for _, req := range []TaskRequest{
		{Task: "status", RepositoryPath: taskRepo},
		{Task: status.Task, RepositoryPath: taskRepo, UploadID: strings.ToUpper(uploadID)},
		{Task: status.Task, RepositoryPath: taskRepo, IntentID: decisionID},
		{Task: status.Task, RepositoryPath: taskRepo, Branch: "preview"},
		{Task: status.Task, RepositoryPath: taskRepo, Environment: "preview"},
		{Task: status.Task, RepositoryPath: taskRepo, Revision: taskOID},
		{Task: status.Task, RepositoryPath: taskRepo, TargetURL: "https://example.org"},
		{Task: "deploy", RepositoryPath: taskRepo, Branch: "main", Revision: taskOID, Environment: "preview"},
		{Task: "deploy", RepositoryPath: taskRepo, Branch: "preview", Revision: taskOID, Environment: "live", TargetURL: "https://example.org"},
		{Task: "deploy", RepositoryPath: taskRepo, Branch: "preview", Revision: taskOID, Environment: "preview", IntentID: decisionID},
		{Task: "deploy", RepositoryPath: taskRepo, Branch: "preview", Revision: taskOID, Environment: "preview", TargetURL: "https://example.org"},
		{Task: "deploy", RepositoryPath: taskRepo, Branch: "preview", Revision: taskOID, Environment: "preview", UploadID: uploadID},
		{Task: "deploy", RepositoryPath: taskRepo, Branch: "main", Revision: taskOID, Environment: "live", TargetURL: "https://example.org", IntentID: "bad"},
	} {
		if _, err := m.TaskToken(t.Context(), DefaultOrigin, req); err != errTaskRequest {
			t.Error("accepted incorrect task fields")
		}
	}
	for _, bad := range []struct{ branch, revision string }{
		{"", taskOID}, {"live", taskOID}, {"bad-", taskOID}, {"a/b", taskOID}, {"Upper", taskOID},
		{strings.Repeat("a", 33), taskOID}, {"a", ""}, {"a", strings.ToUpper(taskOID)},
		{"a", strings.Repeat("0", 64)}, {"a", "abcd1234"},
	} {
		req, confirm := preview, confirmation()
		req.Branch, req.Revision = bad.branch, bad.revision
		confirm.Branch, confirm.Revision = bad.branch, bad.revision
		if _, err := m.TaskToken(t.Context(), DefaultOrigin, req); err != errTaskRequest {
			t.Error("accepted invalid deployment revision or branch")
		}
		if err := m.ConfirmTask(t.Context(), DefaultOrigin, confirm); err != errTaskRequest {
			t.Error("accepted invalid confirmation revision or branch")
		}
	}
	for _, req := range []TaskConfirmation{
		{GrantID: "bad", UploadID: uploadID, RepositoryPath: taskRepo, Branch: "main", Revision: taskOID},
		{GrantID: grantID, UploadID: strings.ToUpper(uploadID), RepositoryPath: taskRepo, Branch: "main", Revision: taskOID},
		{GrantID: grantID, UploadID: uploadID, RepositoryPath: "site.git", Branch: "main", Revision: taskOID},
	} {
		if err := m.ConfirmTask(t.Context(), DefaultOrigin, req); err != errTaskRequest {
			t.Error("accepted invalid confirmation")
		}
	}
	if len(r.Calls()) != 0 {
		t.Fatal("invoked helper on unverified input")
	}
}

func TestTaskGrantStrictDecoding(t *testing.T) {
	res := execx.Result{}
	r := newFakeRunner(map[string]string{credentialHelperBinary: "/bin/helper"}, func(spec execx.Spec, _ recordedCall) (execx.Result, error) {
		if spec.CaptureLimit <= 0 || spec.StderrWriter != nil || spec.StdoutWriter != nil {
			t.Fatal("helper output must be bounded and private")
		}
		return res, nil
	})
	m := New(Options{Runner: r, Env: []string{"HOME=" + t.TempDir()}, Now: taskNow})
	status := TaskRequest{Task: "remote-status", RepositoryPath: taskRepo}
	check := func(req TaskRequest, raw string, valid bool) {
		t.Helper()
		res.Stdout = raw
		grant, err := m.TaskToken(t.Context(), DefaultOrigin, req)
		if valid {
			if err != nil || grant.Token == "" {
				t.Errorf("rejected valid grant: %v", err)
			}
		} else if err != ErrTaskUnknown || grant != (TaskGrant{}) {
			t.Error("invalid reply should return an empty grant and a sanitized error")
		}
	}
	for _, raw := range []string{
		"", "null", "[]", "{}", taskReply + "{}", taskReply + "x", "[" + taskReply + "]",
		strings.Repeat(" ", taskOutputLimit) + taskReply,
		`{"extra":true,` + taskReply[1:], `{"to\u006ben":"different",` + taskReply[1:],
		`{"grant_id":"` + grantID + `",` + taskReply[1:], `{"expires_at":1800000001,` + taskReply[1:],
		strings.Replace(taskReply, `"token"`, `"TOKEN"`, 1),
		strings.Replace(taskReply, `,"token":"opaque-token"`, "", 1),
		strings.Replace(taskReply, `"opaque-token"`, "null", 1),
		strings.Replace(taskReply, grantID, strings.ToUpper(grantID), 1),
		strings.Replace(taskReply, "-4b63-", "-5b63-", 1),
		strings.Replace(taskReply, "-b76f-", "-776f-", 1),
	} {
		check(status, raw, false)
	}
	for _, token := range []string{"", "a b", `a\nb`, `\u0000`, `\u007f`, "é", strings.Repeat("x", 4097),
		"gitat_example", "gitr_example", "gitk_example", "gitd_example", "sess_example"} {
		check(status, strings.Replace(taskReply, "opaque-token", token, 1), false)
	}
	for _, expiry := range []string{"1800000000", "1800000031", "1800000030.0", "180000003e1", "9223372036854775808", `"1800000030"`, "null"} {
		check(status, strings.Replace(taskReply, "1800000030", expiry, 1), false)
	}
	check(status, strings.Replace(taskReply, "opaque-token", strings.Repeat("~", 4096), 1), true)
	check(liveRequest(), strings.Replace(taskReply, "1800000030", "1800000600", 1), true)
	check(liveRequest(), strings.Replace(taskReply, "1800000030", "1800000601", 1), false)
	res.StdoutTruncated = true
	check(status, taskReply, false)
}
