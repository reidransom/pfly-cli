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
	f.write("mise.toml", baseLocalTasks+`[tasks.remote-status]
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
	f.publish("approval_stale", "--confirm")
	p := f.publish("authorization_required").Plan
	f.checkPublished(f.base, f.base, "draft", 0)
	for i, tc := range []struct{ mode, code, push, deploy string }{
		{"failed", misex.CodeDeployFailed, gitx.PushUpdated, "failed"},
		{"invalid", misex.CodeDeployUnverified, gitx.PushUpToDate, "unverified"},
		{"wrong", misex.CodeDeployUnverified, gitx.PushUpToDate, "unverified"},
		{"", "", gitx.PushUpToDate, "succeeded"},
	} {
		f.env = execx.MergeEnv(f.env, "SHARE_MODE="+tc.mode)
		if i > 0 {
			f.publish("authorization_required")
		}
		got := f.publish(tc.code, "--confirm")
		if tc.code != "" {
			checkDeployFailure(t, tc.mode, got)
		}
		if got.Push != tc.push || got.Deploy != tc.deploy || got.Revision != p.Revision || got.WorkspaceBranch != "draft" ||
			tc.code == "" && (got.LiveWebsiteChanged == nil || !*got.LiveWebsiteChanged || got.URL != p.TargetURL) ||
			f.git("rev-parse", "HEAD") != p.Revision || f.git("status", "--porcelain") != "" {
			t.Fatalf("unexpected result: %+v", got)
		}
		f.checkPublished(p.Revision, p.Revision, "draft", i+1)
		if i == 0 {
			// A fresh confirmation of the same revision must retry deployment only.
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
			got := f.publish(tc.code, "--confirm")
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
	revision := f.publish("authorization_required").Plan.Revision
	a, out, diag := newIsolatedApp(f.env, f.dir, &spyBrowser{}, &spyAuthService{})
	code := ExecuteCommand(NewRootCommand(a), a, []string{"publish", "--confirm"})
	if code != 0 || !strings.Contains(out.String(), "Your Live Website has been published.") ||
		!strings.Contains(out.String(), "https://live.example.org") {
		t.Fatalf("unexpected output: %d %s %s", code, out, diag)
	}
	f.checkPublished(revision, revision, "draft", 1)
}

func TestPublishHumanFailure(t *testing.T) {
	t.Parallel()
	f := publishFixture(t)
	revision := f.git("rev-parse", "HEAD")
	for i, tc := range []struct{ mode, message, recovery string }{
		{"failed", "Could not publish your Live Website.", statusRecovery},
		{"invalid", "Could not confirm whether your Live Website was published.", statusRecovery},
		{"wrong", "The published address did not match the reviewed Live Website.", statusRecovery},
		{"dirty", "Your website was published, but the workspace could not be restored.", "Do not publish again. Your workspace is on main. Check for unfinished changes and return to draft when safe."},
	} {
		f.env = execx.MergeEnv(f.env, "SHARE_MODE="+tc.mode)
		f.publish("authorization_required")
		a, out, diag := newIsolatedApp(f.env, f.dir, &spyBrowser{}, &spyAuthService{})
		code := ExecuteCommand(NewRootCommand(a), a, []string{"publish", "--confirm"})
		progress, branch := "✓ Your changes are already online.\n", "draft"
		if i == 0 {
			progress = "✓ Saved your changes online.\n"
		}
		if tc.mode == "dirty" {
			progress += "Your Live Website has been published.\nhttps://live.example.org\n"
			branch = "main"
		}
		if code != 1 || out.String() != progress || !strings.HasSuffix(diag.String(), "Error: "+tc.message+"\n"+tc.recovery+"\n") ||
			strings.Count(diag.String(), "Error: ") != 1 || strings.Contains(diag.String(), "secret-example") || strings.Contains(diag.String(), "https://") {
			t.Fatalf("%s: unexpected human failure: %d %s %s", tc.mode, code, out, diag)
		}
		f.checkPublished(revision, revision, branch, i+1)
	}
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
			code := ExecuteCommand(root, a, []string{"publish", "--confirm", "--json"})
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

func (f *shareFixture) publishReport(wantError string, wantCommit bool, args ...string) deploymentReport {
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
		got.CommitCreated != wantCommit || got.Branch != "main" || !strings.Contains(out.String(), "\"live_website_changed\"") ||
		len(browser.urls) > 0 || strings.Contains(out.String()+diag.String(), "secret-example") {
		f.t.Fatalf("expected error=%q commit=%v, got %d %s %s", wantError, wantCommit, code, out, diag)
	}
	return got.deploymentReport
}

func TestPublishPreReviewSave(t *testing.T) {
	t.Parallel()
	f := publishFixture(t)
	before := f.git("rev-parse", "HEAD")

	// Dirty edit is saved locally before review, leaving main and origin untouched.
	f.write("page.html", "<h1>Direct publish</h1>\n")
	review := f.publishReport("authorization_required", true, "-m", "Update homepage headline")
	after := f.git("rev-parse", "HEAD")
	if after == before || review.Plan == nil || review.Plan.Revision != after ||
		review.Plan.Subject != "Update homepage headline" || review.Plan.TargetURL != "https://live.example.org" ||
		review.Revision != after || review.Push != gitx.PushNotAttempted || review.Deploy != "not_attempted" ||
		f.git("status", "--porcelain") != "" {
		t.Fatalf("unexpected dirty review result: %+v (before=%s after=%s)", review, before, after)
	}
	f.checkPublished(f.base, f.base, "draft", 0)

	// Confirming with new unsaved edits must fail without committing, pushing, or deploying.
	f.write("page.html", "<h1>Unreviewed edit</h1>\n")
	dirtyConfirm := f.publishReport(gitx.CodeDirtyWorktree, false, "--confirm")
	if dirtyConfirm.Push != gitx.PushNotAttempted || dirtyConfirm.Deploy != "not_attempted" ||
		f.git("rev-parse", "HEAD") != after {
		t.Fatalf("unexpected dirty confirm result: %+v", dirtyConfirm)
	}
	f.checkPublished(f.base, f.base, "draft", 0)

	// Revert the unreviewed edit, re-review cleanly (no new commit), then confirm.
	f.write("page.html", "<h1>Direct publish</h1>\n")
	cleanReview := f.publishReport("authorization_required", false)
	if cleanReview.Plan == nil || cleanReview.Plan.Revision != after || f.git("rev-parse", "HEAD") != after {
		t.Fatalf("unexpected clean re-review: %+v", cleanReview)
	}
	published := f.publishReport("", false, "--confirm")
	if published.Push != gitx.PushUpdated || published.Deploy != "succeeded" || published.Revision != after ||
		published.URL != "https://live.example.org" || published.LiveWebsiteChanged == nil || !*published.LiveWebsiteChanged {
		t.Fatalf("unexpected publish result: %+v", published)
	}
	f.checkPublished(after, after, "draft", 1)
}

func TestPublishPreReviewSaveSyncRequired(t *testing.T) {
	t.Parallel()
	f := publishFixture(t)
	before := f.git("rev-parse", "HEAD")
	other := f.git("commit-tree", "HEAD^{tree}", "-p", f.base, "-m", "online live change")
	f.git("push", "origin", other+":refs/heads/main")
	f.write("local.txt", "unsaved local work\n")

	// Dirty work is safely committed locally before returning sync_required so pfly sync can run immediately.
	got := f.publishReport(gitx.CodeSyncRequired, true, "-m", "Local update")
	saved := f.git("rev-parse", "HEAD")
	if saved == before || got.Revision != saved || f.git("status", "--porcelain") != "" || !strings.Contains(got.Recovery, "pfly sync") {
		t.Fatalf("expected local commit before sync_required, got %+v", got)
	}
	f.checkPublished(f.base, other, "draft", 0)
}

func TestPublishPreReviewSaveGuardrails(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*shareFixture)
		args  []string
		want  string
	}{
		{"empty message", func(f *shareFixture) { f.write("a.txt", "x") }, []string{"-m", "   "}, "invalid_message"},
		{"message with confirm", nil, []string{"--confirm", "-m", "nope"}, "invalid_flags"},
		{"on main", func(f *shareFixture) { f.git("switch", "main"); f.write("a.txt", "x") }, nil, gitx.CodeInvalidBranchName},
		{"detached", func(f *shareFixture) { f.git("switch", "--detach"); f.write("a.txt", "x") }, nil, gitx.CodeDetachedHead},
		{"missing mise", func(f *shareFixture) { _ = os.Remove(filepath.Join(f.dir, "mise.toml")) }, nil, misex.CodeMissingMiseTOML},
		{"missing identity", func(f *shareFixture) {
			f.env = execx.MergeEnv(f.env, "GIT_AUTHOR_NAME=")
			f.write("a.txt", "x")
		}, nil, gitx.CodeIdentityMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := publishFixture(t)
			if tc.setup != nil {
				tc.setup(f)
			}
			before := f.git("rev-parse", "HEAD")
			got := f.publishReport(tc.want, false, tc.args...)
			if f.git("rev-parse", "HEAD") != before || got.Push != gitx.PushNotAttempted || got.Deploy != "not_attempted" {
				t.Fatalf("guardrail %s mutated history: %+v", tc.name, got)
			}
		})
	}
}
