package cli

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/gitx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

const (
	dashSite = "https://team.r2ware.dev/git/site.git"
	firstID  = "32317240-4c86-4a90-beb2-b2d5edf55617"
	retryID  = "32317240-4c86-4a90-beb2-b2d5edf55618"
)

func TestDashPublishTarget(t *testing.T) {
	for _, dest := range []string{"site", "https://example.org/git/site.git", "https://r2ware.dev.example.org/git/site.git", "http://r2ware.dev/git/site.git", "git@r2ware.dev:git/site.git", "/repo.git"} {
		if target, err := dashPublishTarget(dest); err != nil || target.Origin != "" {
			t.Fatalf("unexpected approval for %s", dest)
		}
	}
	for _, dest := range []string{dashSite + "/", dashSite + "?query", dashSite + "#fragment", "https://me@r2ware.dev/git/site.git", "https://r2ware.dev/git/site", "https://r2ware.dev/git/%73ite.git", "https://r2ware.dev/x/../git/site.git", "https://r2ware.dev/git//site.git", "https://r2ware.dev/git/example.org.git"} {
		if _, err := dashPublishTarget(dest); err == nil {
			t.Fatalf("accepted %s", dest)
		}
	}
}

// Exercise real Git and mise against a local bare origin or pfly. Substitute
// the Dash URL only on inspection, so no test command can contact Dash.
type approvalRunner struct {
	execx.Runner
	f                                        *shareFixture
	pfly                                     string // Optional local path that represents the managed URL.
	mode, intent                             string
	plan                                     *publishPlan
	cancel                                   context.CancelFunc
	approvals, switches, pushes, deployments int
	deployGrants, confirmations              int
	phases                                   []string
	share                                    bool
}

func (r *approvalRunner) LookPath(name string) (string, error) {
	if name == "git-credential-r2ware" {
		return "/bin/helper", nil
	}
	return r.Runner.LookPath(name)
}

func (r *approvalRunner) Run(ctx context.Context, spec execx.Spec) (execx.Result, error) {
	t := r.f.t
	args := spec.Args
	env := execx.MergeEnv(spec.Env, spec.ExtraEnv...)
	joined := strings.Join(args, " ")
	if strings.Contains(joined, firstID) || strings.Contains(joined, retryID) || strings.Contains(strings.Join(env, " "), "inherited-example") {
		t.Fatalf("unexpected material for %s", joined)
	}
	header, wantURL := "", ""
	if slices.Contains(args, "push") {
		r.pushes++
		if r.intent != "" {
			header = "X-R2ware-Publish-Intent: " + r.intent
			if !slices.Contains(args, "--config-env=http."+dashSite+".extraHeader=PFLY_GIT_HEADER") || !slices.Contains(args, "http."+dashSite+".followRedirects=false") {
				t.Fatalf("missing URL scope: %s", joined)
			}
		}
	}
	phase := ""
	for _, task := range []string{"deploy-prepare", "deploy-build", "deploy-upload", "deploy-finalize"} {
		if slices.Contains(args, task) {
			phase = task
			r.phases = append(r.phases, task)
			if r.plan != nil {
				wantURL = r.plan.TargetURL
			}
			if r.deployGrants != 1 || (task == "deploy-finalize" && r.confirmations != 1) {
				t.Fatal("out of order phase")
			}
			if task == "deploy-finalize" {
				r.deployments++
			}
		}
	}
	if slices.Contains(args, "deploy") {
		r.deployments++
		if r.plan != nil {
			wantURL = r.plan.TargetURL
		}
		if r.intent != "" && strings.Contains(strings.Join(env, "\n"), r.intent) {
			t.Fatal("approval leaked to deployment environment")
		}
	}
	for key, want := range map[string]string{"PFLY_GIT_HEADER": header, "R2WARE_PUBLISH_INTENT": "", "PFLY_TARGET_URL": wantURL} {
		if got, ok := execx.EnvValue(env, key); got != want || ok != (want != "") {
			t.Fatalf("incorrect %s for %s", key, joined)
		}
	}
	if spec.Name == "/bin/helper" {
		if args[0] != "approve-publish" {
			if r.mode == "changed during status" {
				r.f.git("remote", "set-url", "--push", "pfly", r.f.bare)
			}
			return r.taskRequest(spec)
		}
		r.approvals++
		if r.plan == nil || r.mode == "ordinary" || r.switches != 0 || r.pushes != 0 || r.deployments != 0 {
			t.Fatal("helper called out of order")
		}
		raw, err := io.ReadAll(spec.Stdin)
		want, _ := json.Marshal(auth.PublishRequest{RepositoryPath: "/git/site.git", TargetBranch: "main", OldOID: r.plan.BaseRevision, NewOID: r.plan.Revision, TargetURL: r.plan.TargetURL})
		if headless, _ := execx.EnvValue(env, "R2WARE_GIT_NO_BROWSER"); headless != "1" || joined != "approve-publish --json https://team.r2ware.dev" || err != nil || string(raw) != string(want) {
			t.Fatalf("unexpected helper request: %s %s", joined, raw)
		}
		_, _ = io.WriteString(spec.StderrWriter, "secret-example\n")
		switch r.mode {
		case "malformed":
			return execx.Result{Stdout: `{"mode":"publish","secret":"secret-example"}`}, nil
		case "denied":
			return execx.Result{Stderr: "r2ware: live publication denied\n", ExitCode: 1}, nil
		case "expired":
			return execx.Result{Stderr: "r2ware: live publication approval expired\n", ExitCode: 1}, nil
		case "cancelled":
			r.cancel()
			return execx.Result{}, context.Canceled
		case "changed base":
			r.f.git("push", "origin", "HEAD:refs/heads/main")
		case "changed remote":
			r.f.git("remote", "set-url", "pfly", r.f.bare)
		case "stale":
			r.f.git("commit", "--allow-empty", "-m", "changed while waiting")
		}
		if r.intent == "" {
			return execx.Result{Stdout: `{"mode":"publish"}`}, nil
		}
		return execx.Result{Stdout: `{"mode":"once","intent_id":"` + r.intent + `"}`}, nil
	}
	if slices.Contains(args, "switch") {
		r.switches++
		if r.mode != "ordinary" && r.approvals != 1 {
			t.Fatal("switched before approval")
		}
	}
	res, err := r.Runner.Run(ctx, spec)
	if err == nil && r.mode == "lost push" && slices.Contains(args, "push") {
		return execx.Result{ExitCode: -1}, context.Canceled
	}
	if phase != "" {
		r.afterPhase(phase, &res)
	}
	if err == nil && r.mode != "ordinary" && slices.Contains(args, "get-url") && (r.pfly == "" || res.Stdout == r.pfly+"\n") {
		res.Stdout = dashSite + "\n"
		if r.mode == "destination" {
			res.Stdout = "https://team.r2ware.dev/git/site\n"
		}
	}
	return res, err
}

func (r *approvalRunner) run(flags ...string) (int, string, string) {
	t := r.f.t
	t.Helper()
	a, out, diag := newIsolatedApp(r.f.env, r.f.dir, &spyBrowser{}, &spyAuthService{})
	r.Runner = a.Runner
	a.Runner = r
	root := NewRootCommand(a)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r.cancel = cancel
	root.SetContext(ctx)
	command := "publish"
	if r.share {
		command = "share"
	}
	args := append([]string{command}, flags...)
	if r.plan != nil {
		args = append(args, "--confirm")
	}
	code := ExecuteCommand(root, a, args)
	output := out.String() + diag.String() + r.f.git("config", "--list")
	for _, secret := range []string{firstID, retryID, managedGrant, managedToken, "secret-example", "X-R2ware-Publish-Intent", "repository_path", "team.r2ware.dev/git/site"} {
		if strings.Contains(output, secret) {
			t.Fatal("unexpected approval material in output or config")
		}
	}
	return code, out.String(), diag.String()
}

func (r *approvalRunner) publish(want string) deploymentReport {
	t := r.f.t
	t.Helper()
	code, out, diag := r.run("--json", "--verbose")
	var got deploymentReport
	if err := json.Unmarshal([]byte(out), &got); err != nil || (code == 0) != (want == "") || (got.Error == nil) != (want == "") || got.Error != nil && got.Error.Code != want {
		t.Fatalf("want %q, got %s %s", want, out, diag)
	}
	return got
}

func TestPublishApprovalErrors(t *testing.T) {
	for _, tc := range []struct{ mode, code, message, technical string }{
		{"destination", "push_destination_mismatch", "This workspace's online address is not configured for publishing. Ask the developer to check the website setup.",
			"Use the HTTPS checkout that matches PFLY_REPOSITORY in the website's root mise.toml."},
		{"malformed", "approval_unavailable", "Could not verify publication approval. Run pfly login to sign in again, then review the publication plan again. If the problem continues, ask the developer to check the sign-in tools.",
			"Could not verify publication approval. Update git-credential-r2ware or sign in again with pfly login, then review the plan again."},
		{"denied", "approval_denied", "Publication was denied. Review your permissions before trying again.", ""},
		{"expired", "approval_expired", "Publication approval expired. Review the plan again.", ""},
		{"cancelled", "publish_cancelled", "Publication cancelled.", ""},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			f := publishFixture(t)
			if tc.mode != "ordinary" {
				managedFixture(f)
			}
			f.env = execx.MergeEnv(f.env, "R2WARE_GIT_NO_BROWSER=1")
			if tc.mode == "destination" {
				f.write("edit", "unsaved")
			}
			before := f.git("rev-parse", "HEAD")
			var machine string
			for _, flags := range [][]string{nil, {"--verbose"}, {"--json"}, {"--json", "--verbose"}} {
				r := &approvalRunner{f: f, mode: tc.mode}
				if tc.mode != "destination" {
					r.plan = r.publish("authorization_required").Plan
				}
				exit, out, diag := r.run(flags...)
				if exit != 1 || r.switches+r.pushes+r.deployments != 0 || (r.approvals == 1) != (r.plan != nil) || f.git("rev-parse", "HEAD") != before {
					t.Fatalf("%v: unexpected exit or side effect: %d %s %s", flags, exit, out, diag)
				}
				f.checkPublished(f.base, f.base, "draft", 0)
				if slices.Contains(flags, "--json") {
					assertJSONError(t, out, "publish", tc.code, firstNonEmpty(tc.technical, tc.message), "")
					if machine != "" && machine != out {
						t.Fatalf("verbose changed JSON: %s vs %s", machine, out)
					}
					machine = out
					continue
				}
				want := "Error: " + tc.message + "\n"
				if slices.Contains(flags, "--verbose") && tc.technical != "" {
					want += tc.technical + "\n"
				}
				prefix, ok := strings.CutSuffix(diag, want)
				if out != "" || !ok || len(flags) == 0 && prefix != "" || strings.Contains(prefix, "Error: ") ||
					tc.technical != "" && strings.Contains(prefix, tc.technical) {
					t.Fatalf("%v: stdout %q, stderr %q, want %q", flags, out, diag, want)
				}
			}
		})
	}
}

func TestPublishApproval(t *testing.T) {
	for _, tc := range []struct{ mode, id, code string }{
		{"ordinary", "", ""}, {"full", "", ""}, {"denied", "", "approval_denied"}, {"malformed", "", "approval_unavailable"},
		{"changed base", firstID, "approval_stale"}, {"stale", firstID, "approval_stale"}, {"once", firstID, misex.CodeDeployUnverified},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			f := publishFixture(t)
			if tc.mode != "ordinary" {
				managedFixture(f)
			}
			f.env = execx.MergeEnv(f.env, "R2WARE_PUBLISH_INTENT=inherited-example", "PFLY_TARGET_URL=inherited-example", "PFLY_GIT_HEADER=inherited-example")
			state, _ := execx.EnvValue(f.env, "XDG_STATE_HOME")
			storePath, _ := auth.StorePath("", state)
			if err := auth.NewStore(storePath).Upsert("https://team.r2ware.dev", auth.Account{Scope: auth.ScopePreview}); err != nil {
				t.Fatal(err)
			}
			before, _ := os.ReadFile(storePath)
			defer func() {
				if after, err := os.ReadFile(storePath); err != nil || string(before) != string(after) {
					t.Error("changed account state")
				}
			}()
			r := &approvalRunner{f: f, mode: tc.mode, intent: tc.id}
			r.plan = r.publish("authorization_required").Plan

			got := r.publish(tc.code)
			if tc.code != "" && tc.mode != "once" {
				if r.approvals != 1 || r.switches+r.pushes+r.deployments != 0 || got.Push != gitx.PushNotAttempted {
					t.Fatal("premature write")
				}
				tip := f.base
				if tc.mode == "changed base" {
					tip = r.plan.Revision
				}
				f.checkPublished(f.base, tip, "draft", 0)
				return
			}
			if got.Push != gitx.PushUpdated || r.pushes != 1 || r.deployments != 1 {
				t.Fatalf("unexpected result %+v", got)
			}
			f.checkPublished(r.plan.Revision, r.plan.Revision, "draft", 1)
			if tc.mode == "once" {
				retry := &approvalRunner{f: f, mode: tc.mode, intent: retryID}
				retry.plan = retry.publish("authorization_required").Plan
				got = retry.publish("")
				if got.Push != gitx.PushUpToDate || retry.approvals != 1 || retry.pushes != 0 || retry.deployments != 1 || retry.plan.BaseRevision != r.plan.Revision {
					t.Fatalf("unexpected retry %+v", got)
				}
				f.checkPublished(r.plan.Revision, r.plan.Revision, "draft", 2)
			}
		})
	}
}
