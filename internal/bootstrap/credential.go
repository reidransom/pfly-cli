package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/reidransom/pfly-cli/internal/execx"
)

const (
	credentialHelperBinary = "git-credential-r2ware"
	credentialHelperName   = "r2ware"
)

var desiredCredentialHelpers = []string{"", credentialHelperName}

// NormalizeOrigin normalizes a URL into scheme://host[:port] with lowercase scheme and host,
// stripping default ports (80 for http, 443 for https), userinfo, path, query, and fragment.
func NormalizeOrigin(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("origin URL is required")
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid origin URL %q: %w", raw, err)
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("invalid origin URL %q: scheme must be http or https", raw)
	}

	hostname := strings.ToLower(u.Hostname())
	if hostname == "" {
		return "", fmt.Errorf("invalid origin URL %q: host is required", raw)
	}

	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}

	var hostPort string
	switch {
	case port != "":
		hostPort = net.JoinHostPort(hostname, port)
	case strings.Contains(hostname, ":"):
		hostPort = "[" + hostname + "]"
	default:
		hostPort = hostname
	}

	return scheme + "://" + hostPort, nil
}

// EnsureR2wareAuthHelper ensures git-credential-r2ware is installed and configures
// credential.<origin>.helper idempotently to ["", "r2ware"] without touching other hosts.
func (b *Bootstrapper) EnsureR2wareAuthHelper(ctx context.Context, origin string) (AuthHelperResult, error) {
	normOrigin, err := NormalizeOrigin(origin)
	if err != nil {
		return AuthHelperResult{}, err
	}

	helperPath, helperInstalled, err := b.ensureCredentialHelperBinary(ctx)
	if err != nil {
		return AuthHelperResult{}, err
	}

	gitPath, ok := b.findExistingGit(ctx, false)
	if !ok {
		if misePath, err := b.lookPath("mise"); err == nil && misePath != "" {
			if resolved, err := b.miseWhich(ctx, misePath, "git"); err == nil && resolved != "" && !b.isDarwinGitStub(ctx, resolved) {
				gitPath = resolved
				ok = true
			}
		}
	}
	if !ok {
		return AuthHelperResult{}, errors.New("functional git is required to configure credential helper")
	}

	configUpdated, err := b.configureCredentialHelper(ctx, gitPath, normOrigin)
	if err != nil {
		return AuthHelperResult{}, err
	}

	return AuthHelperResult{
		Origin:          normOrigin,
		HelperPath:      helperPath,
		HelperInstalled: helperInstalled,
		ConfigUpdated:   configUpdated,
	}, nil
}

func (b *Bootstrapper) ensureCredentialHelperBinary(ctx context.Context) (string, bool, error) {
	if path, err := b.lookPath(credentialHelperBinary); err == nil && path != "" {
		b.verbosef("reusing existing %s at %s", credentialHelperBinary, path)
		return path, false, nil
	}

	misePath, err := b.lookPath("mise")
	if err != nil || misePath == "" {
		return "", false, fmt.Errorf("mise is required to install %s", credentialHelperBinary)
	}

	b.verbosef("installing %s via mise (%s)", credentialHelperBinary, CredentialHelperBackend)
	res, err := b.runner.Run(ctx, execx.Spec{
		Name: misePath,
		Args: []string{"use", "-g", CredentialHelperBackend},
		Dir:  b.homeDir,
		Env:  execx.MergeEnv(b.EffectiveEnv(), "MISE_MINIMUM_RELEASE_AGE=0"),
	})
	if err != nil {
		return "", false, formatCmdError("install "+credentialHelperBinary, res, err)
	}

	if path, err := b.lookPath(credentialHelperBinary); err == nil && path != "" {
		return path, true, nil
	}

	path, err := b.miseWhich(ctx, misePath, credentialHelperBinary)
	if err != nil {
		return "", false, fmt.Errorf("resolve installed %s: %w", credentialHelperBinary, err)
	}
	return path, true, nil
}

func (b *Bootstrapper) configureCredentialHelper(ctx context.Context, gitPath, origin string) (bool, error) {
	key := fmt.Sprintf("credential.%s.helper", origin)

	res, err := b.runner.Run(ctx, execx.Spec{
		Name: gitPath,
		Args: []string{"config", "--global", "--get-all", key},
		Env:  b.EffectiveEnv(),
	})
	if err != nil && res.ExitCode != 1 {
		return false, formatCmdError("read git credential helper config", res, err)
	}

	if err == nil {
		existing := parseGitConfigLines(res.Stdout)
		if slices.Equal(existing, desiredCredentialHelpers) {
			b.verbosef("git credential helper for %s already configured", origin)
			return false, nil
		}
	}

	b.verbosef("configuring git credential helper for %s", origin)
	res, err = b.runner.Run(ctx, execx.Spec{
		Name: gitPath,
		Args: []string{"config", "--global", "--unset-all", key},
		Env:  b.EffectiveEnv(),
	})
	if err != nil && res.ExitCode != 5 {
		return false, formatCmdError("unset existing git credential helper config", res, err)
	}

	for _, value := range desiredCredentialHelpers {
		res, err = b.runner.Run(ctx, execx.Spec{
			Name: gitPath,
			Args: []string{"config", "--global", "--add", key, value},
			Env:  b.EffectiveEnv(),
		})
		if err != nil {
			return false, formatCmdError("set git credential helper config", res, err)
		}
	}

	return true, nil
}

// parseGitConfigLines splits `git config --get-all` stdout into raw values,
// preserving leading empty-string entries (such as `\nr2ware\n` -> ["", "r2ware"]).
func parseGitConfigLines(stdout string) []string {
	stdout = strings.ReplaceAll(stdout, "\r\n", "\n")
	if stdout == "" {
		return nil
	}
	stdout = strings.TrimSuffix(stdout, "\n")
	return strings.Split(stdout, "\n")
}
