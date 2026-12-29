package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/output"
)

var hostingToken = regexp.MustCompile(`^host_[a-zA-Z0-9_-]{43}$`)

// ValidHostingToken never accepts Git credentials or user API keys.
func ValidHostingToken(token string) bool { return hostingToken.MatchString(token) }

var ErrSignedOut = errors.New("cannot verify your account; update git-credential-r2ware and run pfly login for this origin")

// HostingToken rechecks the active account for every operation. Never cache
// the bearer: a long build may span a credential rotation or a sign-out.
func (m *Manager) HostingToken(ctx context.Context, origin string) (string, error) {
	if !ValidDashOrigin(origin) {
		return "", ErrInvalidOrigin
	}
	account, ok, err := m.store.Get(origin)
	if err != nil || !ok {
		return "", ErrSignedOut
	}
	env := execx.MergeEnv(m.effectiveEnv(), envNoBrowser+"=1")
	env = slices.DeleteFunc(env, func(entry string) bool {
		return strings.HasPrefix(entry, "PFLY_") || strings.HasPrefix(entry, "R2WARE_PUBLISH_INTENT=") ||
			strings.HasPrefix(entry, "TAKEOFF_API_TOKEN=") || strings.HasPrefix(entry, "DASH_API_TOKEN=")
	})
	helper, err := m.lookPath(credentialHelperBinary, env)
	if err != nil || helper == "" {
		return "", ErrSignedOut
	}
	identity, err := m.identity(ctx, helper, origin, env, true)
	if err != nil {
		return "", err
	}
	if identity.Name != account.Name || identity.Email != account.Email {
		return "", ErrSignedOut
	}
	return identity.token, nil
}

type helperIdentity struct {
	Name, Email string
	token       string
}

func (m *Manager) identity(ctx context.Context, helper, origin string, env []string, private bool) (helperIdentity, error) {
	var id helperIdentity
	var gotOrigin string
	var expires int64
	fields := map[string]any{"origin": &gotOrigin, "name": &id.Name, "email": &id.Email}
	args := []string{"whoami", "--json", origin}
	if private {
		args = []string{"hosting-token", origin}
		fields["token"], fields["expires_at"] = &id.token, &expires
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return helperIdentity{}, err
	}
	res, err := m.runner.Run(ctx, execx.Spec{Name: helper, Args: args, Dir: m.homeDir, Env: env, CaptureLimit: 64 << 10})
	if ctx.Err() != nil {
		return helperIdentity{}, ctx.Err()
	}
	// No helper output or subprocess error can safely be included in diagnostics.
	if err != nil || res.ExitCode != 0 || res.StdoutTruncated || !exactFields(res.Stdout, fields) || gotOrigin != origin ||
		strings.TrimSpace(id.Email) == "" || !safeIdentity(id.Name) || !safeIdentity(id.Email) ||
		private && (!ValidHostingToken(id.token) || expires <= m.now().Unix()) {
		return helperIdentity{}, ErrSignedOut
	}
	return id, nil
}

func safeIdentity(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) == -1 && output.Redact(s) == s
}

// Consume each required helper field once. A legacy scoped identity, duplicate
// key or case alias must not silently become a valid account.
func exactFields(raw string, fields map[string]any) bool {
	d := json.NewDecoder(strings.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') || !utf8.ValidString(raw) {
		return false
	}
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] == nil || d.Decode(fields[name]) != nil {
			return false
		}
		delete(fields, name)
	}
	end, err := d.Token()
	return err == nil && end == json.Delim('}') && len(fields) == 0 && d.Decode(new(any)) == io.EOF
}
