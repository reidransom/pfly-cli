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
test "$(git branch --show-current)" = draft && test "$(git rev-parse HEAD)" = "$PFLY_REVISION" || exit 2
printf '%s %s %s\n' "$PFLY_BRANCH" "$PFLY_REVISION" "$PFLY_ENVIRONMENT" >> "$SHARE_LOG"
case "$SHARE_MODE" in
  failed) echo 'password=secret-example' >&2; exit 1 ;;
  invalid) echo 'secret-example'; exit 0 ;;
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
		!strings.Contains(out.String(), "\"live_website_changed\"") ||
		len(browser.urls) > 0 || strings.Contains(out.String()+diag.String(), "secret-example") {
		f.t.Fatalf("expected %q, got %d %s %s", wantError, code, out, diag)
	}
	return got.deploymentReport
}

func (f *shareFixture) checkPublished(draft string, count int) {
	f.t.Helper()
	want := f.base + " refs/heads/main"
	if draft != "" {
		want = draft + " refs/heads/draft\n" + want
	}
	log, err := os.ReadFile(f.log)
	if f.git("rev-parse", "main") != f.base || f.git("branch", "--show-current") != "draft" || runGitOrFail(f.t, f.env, f.bare, "show-ref") != want ||
		(err != nil && !os.IsNotExist(err)) || string(log) != strings.Repeat("main "+draft+" live\n", count) {
		f.t.Fatalf("unexpected checkout, refs or deployment %q %v", log, err)
	}
}

func TestPublishGenericProvider(t *testing.T) {
	f := publishFixture(t)
	f.write("index.html", "coming soon")
	review := f.publish("authorization_required", "-m", "Coming soon")
	if !review.CommitCreated || review.Plan == nil || review.Plan.Subject != "Coming soon" || review.Plan.SourceBranch != "draft" || review.Plan.TargetURL != "https://live.example.org" || review.Plan.Generation != nil {
		t.Fatalf("invalid review %+v", review)
	}
	f.checkPublished("", 0)
	for i, tc := range []struct{ mode, want string }{{"failed", misex.CodeDeployFailed}, {"invalid", misex.CodeDeployUnverified}, {"wrong", misex.CodeDeployUnverified}, {"", ""}} {
		if i > 0 {
			f.publish("authorization_required")
		}
		f.env = execx.MergeEnv(f.env, "SHARE_MODE="+tc.mode)
		got := f.publish(tc.want, "--confirm")
		if got.CommitCreated || got.Revision != review.Revision || got.Branch != "draft" {
			t.Fatalf("wrong source: %+v", got)
		}
		if tc.want != "" {
			checkDeployFailure(t, tc.mode, got)
		} else if got.URL != review.Plan.TargetURL || !*got.LiveWebsiteChanged {
			t.Fatalf("wrong result %+v", got)
		}
		f.publish("approval_stale", "--confirm")
		f.checkPublished(review.Revision, i+1)
	}
}

func TestPublishCheckout(t *testing.T) {
	for _, branch := range []string{"main", "placeholder", "v2"} {
		t.Run(branch, func(t *testing.T) {
			f := newDeployFixture(t, branch)
			if branch == "v2" {
				independent := f.git("commit-tree", "HEAD^{tree}", "-m", "Independent redesign")
				f.git("switch", "--detach", independent)
				f.git("switch", "-C", "v2")
			}
			f.write("index.html", branch+" release")
			_, review := f.command("publish")
			if review.Plan == nil || review.Plan.Revision != f.git("rev-parse", "HEAD") || !review.CommitCreated {
				t.Fatalf("review %+v %+v", review, review.Error)
			}
			if code, got := f.command("publish", "--confirm"); code != 0 || f.built != branch+" release" || f.git("branch", "--show-current") != branch || runGitOrFail(t, f.env, f.website, "rev-parse", branch) != review.Revision || got.URL != f.live.URL {
				t.Fatalf("publication %+v %+v", got, got.Error)
			}
			if branch != "main" && (f.git("rev-parse", "main") != f.base || runGitOrFail(t, f.env, f.website, "rev-parse", "main") != f.base) {
				t.Fatal("moved unrelated main")
			}
			if code, got := f.command("publish", "--confirm"); code == 0 || got.Error.Code != "approval_stale" || len(f.phases) != 5 {
				t.Fatalf("replayed publication: %+v", got)
			}
		})
	}
}

func TestPublishUnsafeCheckout(t *testing.T) {
	for _, mode := range []string{"mixed", "detached", "local only", "--name", "--tag", "--branch", "--commit"} {
		t.Run(mode, func(t *testing.T) {
			f := newDeployFixture(t, "draft")
			before := f.git("rev-parse", "HEAD")
			args := []string{"publish", "--json"}
			switch mode {
			case "mixed":
				f.write("staged", "one")
				f.git("add", "staged")
			case "detached", "local only":
				f.git("switch", "--detach")
			default:
				args = append(args, mode, "other")
			}
			if mode != "local only" {
				f.write("edit", "unsaved")
			}
			status := f.git("status", "--porcelain")
			if code, out, _ := f.invoke(args...); code == 0 || f.git("rev-parse", "HEAD") != before || status != f.git("status", "--porcelain") || strings.HasPrefix(mode, "--") && f.tokens != 0 {
				t.Fatalf("unsafe review %s", out)
			}
			if mode == "local only" {
				if code, _ := f.command("publish", "--confirm"); code == 0 {
					t.Fatal("published unreachable detached commit")
				}
			}
			if len(f.phases) != 0 || runGitOrFail(t, f.env, f.bare, "show-ref") != f.base+" refs/heads/main" {
				t.Fatal("side effect from rejected publication")
			}
		})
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
		{"after", gitx.CodePushUnknown, gitx.PushUnknown},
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
			tip := ""
			if tc.mode != "before" {
				tip = p.Revision
			}
			f.checkPublished(tip, 0)
		})
	}
}

func (f *shareFixture) publishReport(wantError string, wantCommit bool, args ...string) deploymentReport {
	f.t.Helper()
	got := f.publish(wantError, args...)
	if got.CommitCreated != wantCommit {
		f.t.Fatalf("expected commit=%v, got %+v", wantCommit, got)
	}
	return got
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
	f.checkPublished("", 0)

	// Confirming with new unsaved edits must fail without committing, pushing, or deploying.
	f.write("page.html", "<h1>Unreviewed edit</h1>\n")
	dirtyConfirm := f.publishReport(gitx.CodeDirtyWorktree, false, "--confirm")
	if dirtyConfirm.Push != gitx.PushNotAttempted || dirtyConfirm.Deploy != "not_attempted" ||
		f.git("rev-parse", "HEAD") != after {
		t.Fatalf("unexpected dirty confirm result: %+v", dirtyConfirm)
	}
	f.checkPublished("", 0)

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
	f.checkPublished(after, 1)
}

func TestPublishPreReviewSaveSyncRequired(t *testing.T) {
	t.Parallel()
	f := publishFixture(t)
	before := f.git("rev-parse", "HEAD")
	other := f.git("commit-tree", "HEAD^{tree}", "-p", f.base, "-m", "online draft change")
	f.git("push", "origin", other+":refs/heads/draft")
	f.write("local.txt", "unsaved local work\n")

	f.publishReport("authorization_required", true, "-m", "Local update")
	got := f.publishReport(gitx.CodeSyncRequired, false, "--confirm")
	saved := f.git("rev-parse", "HEAD")
	if saved == before || got.Revision != saved || f.git("status", "--porcelain") != "" || !strings.Contains(got.Recovery, "pfly sync") {
		t.Fatalf("expected local commit before sync_required, got %+v", got)
	}
	f.checkPublished(other, 0)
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
