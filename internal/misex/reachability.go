package misex

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultReachabilityTimeout is used by IsURLReachable when timeout <= 0.
const DefaultReachabilityTimeout = 5 * time.Second

// ValidateHTTPURL validates that rawURL is an absolute http or https URL with a valid host
// and (if specified) a valid TCP port.
func ValidateHTTPURL(rawURL string) (*url.URL, error) {
	if rawURL == "" {
		return nil, errors.New("URL is empty")
	}
	if strings.TrimSpace(rawURL) != rawURL {
		return nil, fmt.Errorf("URL %q contains leading or trailing whitespace", rawURL)
	}
	if strings.ContainsAny(rawURL, " \t\r\n") {
		return nil, fmt.Errorf("URL %q contains whitespace", rawURL)
	}

	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid URL %q: %w", rawURL, err)
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("URL %q must use http or https scheme", rawURL)
	}

	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("URL %q is missing a host", rawURL)
	}

	if portStr := u.Port(); portStr != "" {
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("URL %q has invalid port %q", rawURL, portStr)
		}
	}

	return u, nil
}

// IsURLReachable performs a TCP reachability probe against the parsed URL's host and port.
// It returns true if a TCP connection succeeds within timeout, and false otherwise.
func IsURLReachable(ctx context.Context, rawURL string, timeout time.Duration) bool {
	u, err := ValidateHTTPURL(rawURL)
	if err != nil {
		return false
	}

	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = DefaultReachabilityTimeout
	}

	port := u.Port()
	if port == "" {
		if strings.EqualFold(u.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}

	addr := net.JoinHostPort(u.Hostname(), port)
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dialer := &net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(probeCtx, "tcp", addr)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
