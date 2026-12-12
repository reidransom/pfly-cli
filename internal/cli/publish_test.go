package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

func publishFixture(t *testing.T) *shareFixture {
	t.Helper()
	f := newShareFixture(t, "draft")
	f.write("mise.toml", `[tasks.remote-status]
run = '''
echo '`+reviewStatus+`'
'''

[tasks.deploy]
run = '''
test "$(git branch --show-current)" = main && test "$(git rev-parse HEAD)" = "$PFLY_REVISION" || exit 2
printf '%s %s %s\n' "$PFLY_BRANCH" "$PFLY_REVISION" "$PFLY_ENVIRONMENT" >> "$SHARE_LOG"
case "$SHARE_MODE" in
  failed) echo 'password=secret-example' >&2; exit 1 ;;
  invalid) echo 'secret-example'; exit 0 ;;
  dirty) echo 'later edit' > later ;;
  wrong) echo '{"url":"https://elsewhere.example.org","environment":"live","branch":"main"}'; exit 0 ;;
esac
echo '{"url":"https://live.example.org","environment":"live","branch":"main"}'
'''
`)
	f.git("commit", "-am", "Publish this revision")
	return f
}

func (f *shareFixture) publish(wantError string, args ...string) deploymentReport {
	f.t.Helper()
	browser := &spyBrowser{}
	a, out, diag := newIsolatedApp(f.env, filepath.Dir(f.dir), browser, &spyAuthService{})
	code := ExecuteCommand(NewRootCommand(a), a, append([]string{"publish", "--dir", "site/nested", "--json", "--verbose"}, args...))
	var got struct {
		OK      bool
		Command string
		deploymentReport
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Command != "publish" || got.OK != (code == 0) ||
		got.OK != (wantError == "") || got.OK != (got.Error == nil) || got.Error != nil && got.Error.Code != wantError ||
		got.CommitCreated || got.Branch != "main" || !strings.Contains(out.String(), "\"live_website_changed\"") ||
		len(browser.urls) > 0 || strings.Contains(out.String()+diag.String(), "secret-example") {
		f.t.Fatalf("expected %q, got %d %s %s", wantError, code, out, diag)
	}
	return got.deploymentReport
}

func (f *shareFixture) checkPublished(local, remote, branch string, count int) {
	f.t.Helper()
	main := f.git("for-each-ref", "--format=%(objectname)", "refs/heads/main")
	refs := runGitOrFail(f.t, f.env, f.bare, "show-ref")
	log, err := os.ReadFile(f.log)
	if main != local || refs != remote+" refs/heads/main" || f.git("branch", "--show-current") != branch ||
		(err != nil && !os.IsNotExist(err)) || string(log) != strings.Repeat("main "+remote+" live\n", count) {
		f.t.Fatalf("unexpected refs, checkout or deployments: %q %q %q %q %v", main, refs, f.git("branch", "--show-current"), log, err)
	}
}

func TestPublishDeployRetry(t *testing.T) {
	t.Parallel()
	f := publishFixture(t)
	f.publish("invalid_timeout", "--timeout=0")
	f.publish("approval_stale", "--confirm=")
	p := f.publish("authorization_required").Plan
	f.checkPublished(f.base, f.base, "draft", 0)
	for i, tc := range []struct{ mode, code, push, deploy string }{
		{"failed", misex.CodeDeployFailed, gitx.PushUpdated, "failed"},
		{"invalid", misex.CodeDeployUnverified, gitx.PushUpToDate, "unverified"},
		{"wrong", misex.CodeDeployUnverified, gitx.PushUpToDate, "unverified"},
		{"", "", gitx.PushUpToDate, "succeeded"},
	} {
		f.env = execx.MergeEnv(f.env, "SHARE_MODE="+tc.mode)
		got := f.publish(tc.code, "--confirm", p.Revision)
		if got.Push != tc.push || got.Deploy != tc.deploy || got.Revision != p.Revision || got.WorkspaceBranch != "draft" ||
			tc.code != "" && (got.LiveWebsiteChanged != nil || got.URL != "" || !strings.Contains(got.Recovery, "pfly status")) ||
			tc.code == "" && (got.LiveWebsiteChanged == nil || !*got.LiveWebsiteChanged || got.URL != p.TargetURL) ||
			f.git("rev-parse", "HEAD") != p.Revision || f.git("status", "--porcelain") != "" {
			t.Fatalf("unexpected result: %+v", got)
		}
		f.checkPublished(p.Revision, p.Revision, "draft", i+1)
		if i == 0 {
			// A fresh confirmation of the same SHA must retry deployment only.
			f.write(".git/hooks/pre-push", "#!/bin/sh\nexit 1\n")
		}
	}
}

func TestPublishPushRecovery(t *testing.T) {
	for _, tc := range []struct{ mode, code, push string }{
		{"absent", gitx.CodeAccessDenied, gitx.PushRejected},
		{"behind", gitx.CodeAccessDenied, gitx.PushRejected},
		{"in use", gitx.CodeWorkspaceBusy, gitx.PushNotAttempted},
		{"moved", gitx.CodeSyncRequired, gitx.PushUpdated},
		{"dirty", gitx.CodeDirtyWorktree, gitx.PushNotAttempted},
		{"restore", "workspace_restore_failed", gitx.PushUpdated},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			f := publishFixture(t)
			local, remote, branch, count := f.base, f.base, "draft", 0
			rev := f.git("rev-parse", "HEAD")
			switch tc.mode {
			case "absent", "behind":
				if tc.mode == "absent" {
					f.git("branch", "-D", "main")
					local = ""
				} else {
					remote = rev
					f.git("push", "origin", "HEAD:refs/heads/main")
					f.git("commit", "--allow-empty", "-m", "next")
				}
				f.write(filepath.Join(f.bare, "hooks/pre-receive"), "#!/bin/sh\necho 'permission denied password=secret-example' >&2\nexit 1\n")
			case "moved":
				local = rev
				f.write(filepath.Join(f.bare, "hooks/post-receive"), "#!/bin/sh\ngit update-ref refs/heads/main "+f.base+"\n")
			case "dirty":
				f.write(".git/hooks/post-checkout", "#!/bin/sh\necho 'later edit' > later\n")
				branch = "main"
			case "restore":
				f.env = execx.MergeEnv(f.env, "SHARE_MODE=dirty")
				local, remote, branch, count = rev, rev, "main", 1
			}
			p := f.publish("authorization_required").Plan
			if tc.mode == "in use" {
				f.git("worktree", "add", filepath.Join(t.TempDir(), "other"), "main")
			}
			got := f.publish(tc.code, "--confirm", p.Revision)
			if got.Push != tc.push || got.WorkspaceBranch != branch || got.LiveWebsiteChanged == nil ||
				(count == 0 && (got.Deploy != "not_attempted" || *got.LiveWebsiteChanged || got.URL != "")) ||
				(count == 1 && (got.Deploy != "succeeded" || !*got.LiveWebsiteChanged || got.URL != p.TargetURL || !strings.Contains(got.Recovery, "Do not publish"))) {
				t.Fatalf("unexpected result: %+v", got)
			}
			f.checkPublished(local, remote, branch, count)
			if branch == "main" {
				if data, err := os.ReadFile(filepath.Join(f.dir, "later")); err != nil || string(data) != "later edit\n" {
					t.Fatalf("lost edit: %q %v", data, err)
				}
			} else if f.git("status", "--porcelain") != "" {
				t.Fatal("unexpected dirty checkout")
			}
		})
	}
}

func TestPublishHuman(t *testing.T) {
	t.Parallel()
	f := publishFixture(t)
	f.git("branch", "-D", "main")
	// A caller that already reviewed this commit can publish it directly.
	revision := f.git("rev-parse", "HEAD")
	a, out, diag := newIsolatedApp(f.env, f.dir, &spyBrowser{}, &spyAuthService{})
	code := ExecuteCommand(NewRootCommand(a), a, []string{"publish", "--confirm", revision})
	if code != 0 || !strings.Contains(out.String(), "Your Live Website has been published.") ||
		!strings.Contains(out.String(), "https://live.example.org") || !strings.Contains(diag.String(), revision) {
		t.Fatalf("unexpected output: %d %s %s", code, out, diag)
	}
	f.checkPublished(revision, revision, "draft", 1)
}

type interruptedPush struct {
	execx.Runner
	mode   string
	lost   bool
	cancel context.CancelFunc
}

func (r *interruptedPush) Run(ctx context.Context, spec execx.Spec) (execx.Result, error) {
	if slices.Contains(spec.Args, "push") {
		if r.mode != "before" {
			if res, err := r.Runner.Run(ctx, spec); err != nil {
				return res, err
			}
		}
		r.lost = true
		r.cancel()
		return execx.Result{ExitCode: -1}, context.Canceled
	}
	if r.lost && r.mode == "offline" && slices.Contains(spec.Args, "ls-remote") {
		return execx.Result{ExitCode: -1}, context.DeadlineExceeded
	}
	return r.Runner.Run(ctx, spec)
}

func TestPublishLostPushResponse(t *testing.T) {
	for _, tc := range []struct{ mode, code, push string }{
		{"before", gitx.CodePushUnknown, gitx.PushUnknown},
		{"after", "push_interrupted", gitx.PushUpdated},
		{"offline", gitx.CodePushUnknown, gitx.PushUnknown},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			f := publishFixture(t)
			p := f.publish("authorization_required").Plan
			a, out, diag := newIsolatedApp(f.env, f.dir, &spyBrowser{}, &spyAuthService{})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a.Runner = &interruptedPush{Runner: a.Runner, mode: tc.mode, cancel: cancel}
			root := NewRootCommand(a)
			root.SetContext(ctx)
			code := ExecuteCommand(root, a, []string{"publish", "--confirm", p.Revision, "--json"})
			var got deploymentReport
			if err := json.Unmarshal(out.Bytes(), &got); err != nil || code == 0 || got.Error == nil || got.Error.Code != tc.code ||
				got.Push != tc.push || got.Deploy != "not_attempted" || got.Recovery == "" || got.WorkspaceBranch != "draft" {
				t.Fatalf("unexpected result: %d %s %s", code, out, diag)
			}
			tip := f.base
			if tc.mode != "before" {
				tip = p.Revision
			}
			f.checkPublished(tip, tip, "draft", 0)
		})
	}
}
