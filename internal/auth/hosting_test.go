package auth

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

func TestHostingCredentialRequiresFreshMatchingIdentity(t *testing.T) {
	const origin = "https://team.r2ware.dev:8443"
	store := NewStore(filepath.Join(t.TempDir(), "auth.json"))
	if err := os.WriteFile(store.Path, []byte(`{"version":1,"accounts":{"https://team.r2ware.dev:8443":{"name":"Alice","email":"alice@example.org","scope":"preview"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	token := "host_" + strings.Repeat("x", 43)
	valid := fmt.Sprintf(`{"origin":%q,"name":"Alice","email":"alice@example.org","expires_at":101,"token":%q}`, origin, token)
	raw := valid
	runner := newFakeRunner(map[string]string{credentialHelperBinary: "/bin/helper"}, func(spec execx.Spec, call recordedCall) (execx.Result, error) {
		if !slices.Equal(call.Args, []string{"hosting-token", origin}) || call.Stdin != "" || spec.StdoutWriter != nil || spec.StderrWriter != nil || strings.Contains(strings.Join(call.Env, " "), "ambient") {
			t.Fatal("unsafe helper invocation")
		}
		return execx.Result{Stdout: raw, Stderr: token}, nil
	})
	m := New(Options{Runner: runner, Store: store, Env: []string{"PFLY_API_TOKEN=ambient", "TAKEOFF_API_TOKEN=ambient"}, Now: func() time.Time { return time.Unix(100, 0) }})
	if got, err := m.HostingToken(t.Context(), origin); got != "" || err != ErrSignedOut || len(runner.Calls()) != 0 {
		t.Fatal("accepted legacy account")
	}
	if err := store.Upsert(origin, Account{Name: "Alice", Email: "alice@example.org"}); err != nil {
		t.Fatal(err)
	}
	if got, err := m.HostingToken(t.Context(), origin); got != token || err != nil {
		t.Fatalf("private read failed: %v", err)
	}
	for _, raw = range []string{
		strings.Replace(valid, origin, DefaultOrigin, 1), strings.Replace(valid, "Alice", "Bob", 1),
		strings.Replace(valid, "101", "100", 1), strings.Replace(valid, "host_", "gitat_", 1),
		strings.Replace(valid, "{", `{"token":"duplicate",`, 1), valid + "{}", "",
	} {
		if got, err := m.HostingToken(t.Context(), origin); got != "" || err != ErrSignedOut {
			t.Fatal("used stale or malformed identity")
		}
	}
	data, err := os.ReadFile(store.Path)
	if err != nil || strings.Contains(string(data), "scope") || strings.Contains(string(data), token) || strings.Contains(output.Redact(valid), token) {
		t.Fatal("private or obsolete account data escaped")
	}
}
