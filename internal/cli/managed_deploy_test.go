package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/gitx"
)

const (
	managedToken     = "scoped-private-value"
	managedGrant     = "94acd804-e472-4ed3-94b8-e67ac1e54bd7"
	managedUpload    = "48743b3d-6901-4346-ac00-5223d6ebbb91"
	managedOperation = "e6b65e45-636d-484e-8b7d-10f3c328a6df"
)

func managedFixture(f *shareFixture) {
	f.write("mise.toml", `[env]
PFLY_REPOSITORY = "`+dashSite+`"
`+baseLocalTasks+`
[tasks.remote-status]
run = '''
test -n "$PFLY_API_TOKEN" || exit 1
echo '{"shared_preview":null,"live_website":{"branch":"main","url":"https://live.example.org","deployed":false}}'
'''
[tasks.deploy-prepare]
run = '''
test -n "$PFLY_API_TOKEN" || exit 1
echo '{"cdn_url":"https://cdn.example.org/test/assets/"}'
'''
[tasks.deploy-build]
run = '''
test -z "$PFLY_API_TOKEN" && test "$PFLY_CDN_URL" = "https://cdn.example.org/test/assets/"
'''
[tasks.deploy-upload]
run = '''
test -n "$PFLY_API_TOKEN" || exit 1
echo 'upload_id: `+managedUpload+`; operation_id: `+managedOperation+`; manifest_id: `+strings.Repeat("a", 64)+`' >&2
echo '{"upload_id":"`+managedUpload+`"}'
'''
[tasks.deploy-finalize]
run = '''
test -n "$PFLY_API_TOKEN" && test "$PFLY_UPLOAD_ID" = "`+managedUpload+`" || exit 1
printf '%s %s %s\n' "$PFLY_BRANCH" "$PFLY_REVISION" "$PFLY_ENVIRONMENT" >> "`+f.log+`"
printf '{"upload_id":"%s","operation_id":"`+managedOperation+`","manifest_id":"`+strings.Repeat("a", 64)+`","branch":"%s","environment":"%s","url":"https://%s.example.org"}\n' "$PFLY_UPLOAD_ID" "$PFLY_BRANCH" "$PFLY_ENVIRONMENT" "$PFLY_ENVIRONMENT"
'''
`)
	f.git("commit", "-am", "Configure managed deployment")
}

func (r *approvalRunner) taskRequest(s execx.Spec) (execx.Result, error) {
	t := r.f.t
	in, err := io.ReadAll(s.Stdin)
	if err != nil || r.mode == "ordinary" || !slices.Equal(s.Args[1:], []string{"--json", "https://team.r2ware.dev"}) {
		t.Fatal("wrong helper call")
	}
	const repo = "/git/site.git"
	branch, env, target := "draft", "preview", ""
	if !r.share {
		branch, env, target = "main", "live", "https://live.example.org"
	}
	oid := r.f.git("rev-parse", "HEAD")
	if s.Args[0] == "confirm-task" {
		r.confirmations++
		want, _ := json.Marshal(auth.TaskConfirmation{GrantID: managedGrant, UploadID: managedUpload, RepositoryPath: repo, Branch: branch, Revision: oid})
		if r.deployGrants != 1 || !slices.Equal(r.phases, []string{"deploy-prepare", "deploy-build", "deploy-upload"}) || string(in) != string(want) {
			t.Fatal("wrong confirmation")
		}
		if r.mode == "confirm" {
			return execx.Result{ExitCode: 1, Stderr: "r2ware: task exchange denied"}, nil
		}
		return execx.Result{}, nil
	}
	var req auth.TaskRequest
	if s.Args[0] != "task-token" || json.Unmarshal(in, &req) != nil {
		t.Fatal("wrong exchange")
	}
	ttl := 29
	if req.Task == "deploy" {
		r.deployGrants++
		remote := gitx.DefaultRemote
		if r.pfly != "" {
			remote = gitx.FallbackRemote
		}
		if r.deployGrants > 1 || len(r.phases) > 0 || r.f.git("rev-parse", "refs/remotes/"+remote+"/"+branch) != oid || req != (auth.TaskRequest{Task: "deploy", RepositoryPath: repo, Branch: branch, Revision: oid, Environment: env, TargetURL: target, IntentID: r.intent}) {
			t.Fatal("wrong deployment grant")
		}
		ttl = 590
		if r.mode == "expired grant" {
			ttl = -1
		}
	} else if req != (auth.TaskRequest{Task: "remote-status", RepositoryPath: repo}) {
		t.Fatal("wrong status request")
	}
	return execx.Result{Stdout: fmt.Sprintf(`{"grant_id":"%s","token":"%s","expires_at":%d}`, managedGrant, managedToken, time.Now().Unix()+int64(ttl))}, nil
}

func (r *approvalRunner) afterPhase(phase string, res *execx.Result) {
	switch {
	case phase == "deploy-build" && r.mode == "dirty build", phase == "deploy-upload" && r.mode == "dirty upload":
		r.f.write("untracked", "later edit")
	case phase == "deploy-upload" && r.mode == "drift":
		runGitOrFail(r.f.t, r.f.env, r.f.bare, "update-ref", "refs/heads/draft", r.f.base)
	case phase == "deploy-upload" && r.mode == "cancel":
		r.cancel()
	case phase == "deploy-finalize" && r.mode == "once" && r.intent == firstID:
		res.ExitCode = 1
	case phase == "deploy-finalize" && r.mode == "lost":
		res.Stdout = `{"operation_id":"` + managedOperation + `",`
	}
}

func TestManagedShare(t *testing.T) {
	for _, tc := range []struct {
		mode         string
		n, confirmed int
	}{
		{"first", 4, 1}, {"dirty build", 2, 0}, {"dirty upload", 3, 0}, {"drift", 3, 0}, {"confirm", 3, 1}, {"cancel", 3, 0}, {"expired grant", 0, 0}, {"lost", 4, 1}, {"destination", 0, 0},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			f := newShareFixture(t, "draft")
			managedFixture(f)
			before := f.git("rev-parse", "HEAD")
			f.write("change", "save me")
			r := &approvalRunner{f: f, mode: tc.mode, share: true}
			code, out, diag := r.run("--json", "--verbose")
			var result deploymentReport
			if json.Unmarshal([]byte(out), &result) != nil || (code == 0) != (tc.mode == "first") || r.confirmations != tc.confirmed || len(r.phases) != tc.n {
				t.Fatalf("phases=%v confirmations=%d, got %s %s", r.phases, r.confirmations, out, diag)
			}
			if tc.mode == "destination" {
				if f.git("rev-parse", "HEAD") != before || r.pushes+r.deployGrants != 0 {
					t.Fatal("saved or pushed to mismatched destination")
				}
			} else if r.pushes != 1 || r.deployGrants != 1 || result.Push != gitx.PushUpdated {
				t.Fatal("unexpected pushes or grants")
			}
			if tc.n >= 3 && (result.UploadID != managedUpload || code != 0 && !strings.Contains(result.Recovery, "pfly status --upload "+managedUpload)) {
				t.Fatal(out)
			}
			if tc.n >= 3 && (result.OperationID != managedOperation || result.ManifestID != strings.Repeat("a", 64)) {
				t.Fatal(out)
			}
		})
	}
}

func TestReviewRejectsChangedContractBeforeApproval(t *testing.T) {
	for _, mode := range []string{"binding", "task"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			f := publishFixture(t)
			managedFixture(f)
			r := &approvalRunner{f: f, mode: "full"}
			r.plan = r.publish("authorization_required").Plan
			config := f.git("show", "HEAD:mise.toml") + "\n"
			want := "approval_stale"
			if mode == "binding" {
				config = strings.Replace(config, dashSite, "https://team.r2ware.dev/git/other.git", 1)
				want = gitx.CodePushDestination
			} else {
				config = strings.Replace(config, "/test/assets/", "/changed/assets/", 1)
			}
			f.write("mise.toml", config)
			r.publish(want)
			if r.approvals+r.switches+r.pushes+r.deployGrants != 0 {
				t.Fatal("accepted changed contract")
			}
			f.checkPublished(f.base, f.base, "draft", 0)
		})
	}
}

func TestGenericProviderOnManagedGitHost(t *testing.T) {
	f := newShareFixture(t, "draft")
	r := &approvalRunner{f: f, mode: "no assertion", share: true}
	code, out, diag := r.run("--json")
	if code != 0 || r.approvals+r.deployGrants+r.confirmations != 0 || r.deployments != 1 {
		t.Fatalf("git host must not choose the deployment provider: %s %s", out, diag)
	}
}
