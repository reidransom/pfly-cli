package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/misex"
)

// Serve real Smart HTTP on both routes. Only guarded writes run the
// empty-ref and push-option checks, so a downgrade to ordinary Git is visible.
type initReceiver struct {
	env                          []string
	parent, bare, origin, repo   string
	discovery, guarded, ordinary atomic.Int32
}

func newInitReceiver(t *testing.T, mode string) *initReceiver {
	t.Helper()
	requireRealGitAndMise(t)
	env := isolatedToolEnv(t, t.TempDir())
	parent := t.TempDir()
	const path = "/git/sample-site.git"
	bare := filepath.Join(parent, "git", "sample-site.git")
	runGitOrFail(t, env, parent, "init", "--bare", "--initial-branch=main", bare)
	runGitOrFail(t, env, bare, "config", "http.receivepack", "true")
	runGitOrFail(t, env, bare, "config", "receive.advertisePushOptions", "true")
	hook := `#!/bin/sh
set -eu
if [ "${GUARDED:-}" = 1 ]; then
  [ "$GIT_PUSH_OPTION_COUNT" = 1 ]
  [ "$GIT_PUSH_OPTION_0" = walgit.require-empty=1 ]
  [ -z "$(git for-each-ref)" ]
fi
`
	if err := os.WriteFile(filepath.Join(bare, "hooks", "pre-receive"), []byte(hook), 0700); err != nil {
		t.Fatal(err)
	}
	backend := filepath.Join(runGitOrFail(t, env, parent, "--exec-path"), "git-http-backend")
	s := &initReceiver{parent: parent, bare: bare}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, pass, ok := r.BasicAuth(); !ok || user != "r2ware" || pass != "fixture-token" {
			w.Header().Set("WWW-Authenticate", `Basic realm="Git"`)
			w.WriteHeader(401)
			return
		}
		git := cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + parent, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "HOME=" + parent}}
		switch r.RequestURI {
		case path + "/require-empty/info/refs?service=git-receive-pack":
			n := s.discovery.Add(1)
			if mode == "unsupported" {
				w.WriteHeader(404)
				return
			}
			if mode == "redirect" || mode == "redirect Git" && n == 2 {
				http.Redirect(w, r, path+"/info/refs?service=git-receive-pack", 307)
				return
			}
			r.URL.Path = path + "/info/refs"
			rec := httptest.NewRecorder()
			git.ServeHTTP(rec, r)
			w.Header().Set("Content-Type", rec.Header().Get("Content-Type"))
			if mode == "legacy" {
				w.Write(rec.Body.Bytes())
				return
			}
			header, refs, ok := strings.Cut(rec.Body.String(), "0000")
			if !ok || len(refs) < 8 {
				t.Errorf("bad advertisement: %q", rec.Body)
				w.WriteHeader(500)
				return
			}
			line := strings.Replace(refs[4:len(refs)-4], "\x00", "\x00walgit-require-empty ", 1)
			fmt.Fprintf(w, "%s0000%04x%s0000", header, len(line)+4, line)
			return
		case path + "/require-empty/git-receive-pack":
			s.guarded.Add(1)
			if strings.HasPrefix(mode, "refs/") {
				// Deliver the competing push after Git's final pre-push read.
				cmd := exec.Command("git", "push", bare, "HEAD:"+mode)
				cmd.Dir, cmd.Env = filepath.Join(parent, "writer"), env
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Errorf("competing push: %s %v", out, err)
				}
			}
			if mode == "downgrade" {
				w.WriteHeader(404)
				return
			}
			if mode == "redirect POST" {
				http.Redirect(w, r, path+"/git-receive-pack", 307)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Contains(body, []byte(" atomic ")) {
				t.Error("missing atomic mode")
				w.WriteHeader(400)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			git.Env = append(git.Env, "GUARDED=1")
			r.URL.Path = path + "/git-receive-pack"
			if mode == "lost reply" {
				git.ServeHTTP(httptest.NewRecorder(), r)
				panic(http.ErrAbortHandler)
			}
			if mode == "later writer" {
				rec := httptest.NewRecorder()
				git.ServeHTTP(rec, r)
				cmd := exec.Command("git", "push", bare, "HEAD:refs/heads/work")
				cmd.Dir, cmd.Env = filepath.Join(parent, "writer"), env
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Errorf("later push: %s %v", out, err)
				}
				w.Header().Set("Content-Type", rec.Header().Get("Content-Type"))
				w.Write(rec.Body.Bytes())
				return
			}
		case path + "/info/refs?service=git-receive-pack":
			if mode != "" {
				t.Error("followed redirect to ordinary receive-pack discovery")
			}
		case path + "/git-receive-pack":
			s.ordinary.Add(1)
		}
		git.ServeHTTP(w, r)
	}))
	const host = "test.r2ware.dev"
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{host}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		t.Fatal(err)
	}
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private}}}
	server.StartTLS()
	t.Cleanup(server.Close)
	ca := filepath.Join(parent, "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	// Keep canonical Dash URLs and TLS verification for Git and pFly, but
	// resolve only the disposable test origin and never use a system proxy.
	address := net.JoinHostPort(host, strconv.Itoa(server.Listener.Addr().(*net.TCPAddr).Port))
	s.origin, s.repo = "https://"+address, "https://"+address+path
	s.env = execx.MergeEnv(env, "GIT_TERMINAL_PROMPT=0", "NO_PROXY=*", "no_proxy=*")
	if mode == "" {
		runGitOrFail(t, s.env, parent, "config", "--global", "http."+s.origin+".sslCAInfo", ca)
	} else {
		s.env = execx.MergeEnv(s.env, "GIT_SSL_CAINFO="+ca)
	}
	runGitOrFail(t, s.env, parent, "config", "--global", "http.curloptResolve", address+":127.0.0.1")
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	http.DefaultTransport = &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != address {
			return nil, fmt.Errorf("unexpected address %s", addr)
		}
		return new(net.Dialer).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	runGitOrFail(t, s.env, parent, "config", "--global", "credential.helper", "!f() { echo username=r2ware; echo password=fixture-token; }; f")
	return s
}

func TestInitNeverFallsBack(t *testing.T) {
	for _, tc := range []struct {
		mode             string
		discovery, posts int32
	}{
		{"unsupported", 1, 0}, {"legacy", 1, 0}, {"redirect", 1, 0},
		{"redirect Git", 2, 0}, {"downgrade", 2, 1}, {"redirect POST", 2, 1},
		{"lost reply", 2, 1}, {"insteadOf", 0, 0}, {"pushInsteadOf", 0, 0},
		{"multiple", 0, 0}, {"later writer", 2, 1},
		{"refs/heads/main", 2, 1}, {"refs/heads/placeholder", 2, 1},
		{"refs/heads/work", 2, 1}, {"refs/tags/v1", 2, 1},
		{"existing tag", 0, 0}, {"unresolved HEAD", 0, 0},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			s := newInitReceiver(t, tc.mode)
			want := ""
			switch tc.mode {
			case "insteadOf", "pushInsteadOf":
				runGitOrFail(t, s.env, s.parent, "config", "--global", "url."+s.repo+"."+tc.mode, s.repo+"/require-empty")
			case "multiple":
				runGitOrFail(t, s.env, s.parent, "config", "--global", "--add", "remote.pfly-init.pushurl", s.repo+"/require-empty")
				runGitOrFail(t, s.env, s.parent, "config", "--global", "--add", "remote.pfly-init.pushurl", s.repo)
			case "lost reply":
				want = "refs/heads/main\nrefs/heads/placeholder"
			}
			var winner, winnerRef string
			if strings.HasPrefix(tc.mode, "refs/") || tc.mode == "existing tag" || tc.mode == "unresolved HEAD" || tc.mode == "later writer" {
				writer := filepath.Join(s.parent, "writer")
				runGitOrFail(t, s.env, s.parent, "init", "--initial-branch=work", writer)
				runGitOrFail(t, s.env, writer, "commit", "--allow-empty", "-m", "Import")
				winner = runGitOrFail(t, s.env, writer, "rev-parse", "HEAD")
				winnerRef = tc.mode
				switch tc.mode {
				case "existing tag", "unresolved HEAD":
					winnerRef = map[string]string{"existing tag": "refs/tags/v1", "unresolved HEAD": "refs/heads/work"}[tc.mode]
					runGitOrFail(t, s.env, writer, "push", s.bare, "HEAD:"+winnerRef)
				case "later writer":
					winnerRef = "refs/heads/work"
					want = "refs/heads/main\nrefs/heads/placeholder\n"
				}
				want += winnerRef
			}
			target := filepath.Join(s.parent, "site")
			app, stdout, stderr := newIsolatedApp(s.env, s.parent, &spyBrowser{}, &spyAuthService{})
			if ExecuteCommand(NewRootCommand(app), app, []string{"init", s.repo, "--dir", target}) == 0 {
				t.Fatal("unexpected success")
			}
			if s.discovery.Load() != tc.discovery || s.guarded.Load() != tc.posts || s.ordinary.Load() != 0 {
				t.Fatalf("discovery=%d guarded=%d ordinary=%d: %s %s", s.discovery.Load(), s.guarded.Load(), s.ordinary.Load(), stdout, stderr)
			}
			if _, err := os.Lstat(target); !os.IsNotExist(err) {
				t.Fatal("left a partial checkout")
			}
			if got := runGitOrFail(t, s.env, s.bare, "for-each-ref", "--format=%(refname)"); got != want {
				t.Fatalf("refs: %q, want %q", got, want)
			}
			if winner != "" && runGitOrFail(t, s.env, s.bare, "rev-parse", winnerRef) != winner {
				t.Fatal("changed competing writer's tip")
			}
		})
	}
}

func TestInitOnlyOnceAndPreviewBothStarters(t *testing.T) {
	s := newInitReceiver(t, "")
	env, parent, bare, origin, repository := s.env, s.parent, s.bare, s.origin, s.repo
	auth := &spyAuthService{}
	initSite := func(dir string, wantSuccess bool) {
		t.Helper()
		app, stdout, stderr := newIsolatedApp(env, parent, &spyBrowser{}, auth)
		code := ExecuteCommand(NewRootCommand(app), app, []string{"init", repository, "--dir", dir, "--json"})
		if (code == 0) != wantSuccess {
			t.Fatalf("init code %d: %s %s", code, stdout, stderr)
		}
		if wantSuccess {
			var result map[string]any
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result["workspace"] != dir || result["branch"] != "main" || result["live_website_changed"] != false {
				t.Fatalf("unexpected init result: %s", stdout)
			}
		}
	}
	target := filepath.Join(parent, "website")
	initSite(target, true)
	if len(auth.loginCalls) != 1 || auth.loginCalls[0].Origin != origin {
		t.Fatalf("unexpected sign-in: %+v", auth.loginCalls)
	}
	if got := runGitOrFail(t, env, bare, "for-each-ref", "--format=%(refname)"); got != "refs/heads/main\nrefs/heads/placeholder" {
		t.Fatalf("unexpected refs: %s", got)
	}
	if got := runGitOrFail(t, env, target, "status", "--porcelain"); got != "" {
		t.Fatalf("dirty starter: %s", got)
	}
	if got := runGitOrFail(t, env, target, "branch", "--show-current"); got != "main" {
		t.Fatalf("opened on %s", got)
	}
	if got := runGitOrFail(t, env, target, "rev-parse", "--abbrev-ref", "@{upstream}"); got != "origin/main" {
		t.Fatalf("unexpected upstream: %s", got)
	}
	if got := runGitOrFail(t, env, target, "remote", "get-url", "--push", "origin"); got != repository {
		t.Fatalf("unexpected push destination: %s", got)
	}
	if s.discovery.Load() != 2 || s.guarded.Load() != 1 || s.ordinary.Load() != 0 {
		t.Fatalf("initialization: discovery=%d guarded=%d ordinary=%d", s.discovery.Load(), s.guarded.Load(), s.ordinary.Load())
	}
	before := runGitOrFail(t, env, bare, "show-ref")
	fresh := filepath.Join(parent, "clone")
	runGitOrFail(t, env, parent, "clone", bare, fresh)
	for _, branch := range []string{"main", "placeholder"} {
		if branch == "placeholder" {
			runGitOrFail(t, env, fresh, "switch", branch)
		}
		if got := runGitOrFail(t, env, fresh, "rev-list", "--count", "HEAD"); got != "1" {
			t.Fatalf("%s does not have independent history", branch)
		}
		contract, err := misex.ReadContract(fresh)
		if err != nil || contract.Repository != repository {
			t.Fatalf("%s: %+v, %v", branch, contract, err)
		}
		body, err := os.ReadFile(filepath.Join(fresh, "index.html"))
		marker := map[string]string{"main": "Welcome to your website", "placeholder": "Coming Soon"}[branch]
		if err != nil || !strings.Contains(string(body), marker) {
			t.Fatalf("%s homepage: %s %v", branch, body, err)
		}
	}
	index := filepath.Join(target, "index.html")
	if err := os.WriteFile(index, []byte("unfinished"), 0644); err != nil {
		t.Fatal(err)
	}
	initSite(target, false)
	initSite(filepath.Join(parent, "again"), false)
	if body, err := os.ReadFile(index); err != nil || string(body) != "unfinished" {
		t.Fatal("lost local edits")
	}
	if got := runGitOrFail(t, env, bare, "show-ref"); got != before {
		t.Fatalf("reinitialized website: %s", got)
	}
	runGitOrFail(t, env, target, "fetch", "origin")
	runGitOrFail(t, env, target, "push", "origin", "HEAD:refs/heads/work")
	if s.guarded.Load() != 1 || s.ordinary.Load() != 1 {
		t.Fatalf("after ordinary push: guarded=%d ordinary=%d", s.guarded.Load(), s.ordinary.Load())
	}
}
