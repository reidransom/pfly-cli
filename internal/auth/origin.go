package auth

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/reidransom/pfly-cli/internal/bootstrap"
)

// DefaultOrigin is the default r2ware account origin used when --origin is omitted.
const DefaultOrigin = "https://r2ware.dev"

// ErrInvalidOrigin indicates that a supplied origin URL is malformed or disallowed.
var ErrInvalidOrigin = errors.New("invalid origin")

// NormalizeOrigin validates and normalizes an origin URL into scheme://host[:port].
// Empty input defaults to DefaultOrigin. Non-loopback HTTP origins are rejected.
func NormalizeOrigin(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultOrigin, nil
	}

	norm, err := bootstrap.NormalizeOrigin(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidOrigin, err)
	}

	u, err := url.Parse(norm)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidOrigin, err)
	}

	host := u.Hostname()
	if host == "" || strings.ContainsAny(host, " \t\r\n") {
		return "", fmt.Errorf("%w: invalid host in %q", ErrInvalidOrigin, raw)
	}

	if u.Scheme == "http" && !isLoopbackHost(host) {
		return "", fmt.Errorf("%w: https is required for non-local origin %q", ErrInvalidOrigin, raw)
	}

	return norm, nil
}

// ParseOriginParts normalizes raw and returns its scheme and host[:port] for Git credential input.
func ParseOriginParts(raw string) (origin, scheme, host string, err error) {
	origin, err = NormalizeOrigin(raw)
	if err != nil {
		return "", "", "", err
	}
	u, err := url.Parse(origin)
	if err != nil {
		return "", "", "", fmt.Errorf("%w: %v", ErrInvalidOrigin, err)
	}
	return origin, u.Scheme, u.Host, nil
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}
