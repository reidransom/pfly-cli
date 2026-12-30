package cli

import (
	"context"
	"net/http"
	"time"
)

type previewReadiness struct {
	transport *http.Transport
	timeout   time.Duration
	interval  time.Duration
}

// Use a direct, anonymous connection, independent of the Dash API client.
// The selection has already validated the exact HTTPS URL, including its mount.
func (p previewReadiness) wait(ctx context.Context, address string) bool {
	if p.transport == nil {
		p.transport = &http.Transport{}
	}
	defer p.transport.CloseIdleConnections()
	if p.timeout == 0 {
		p.timeout = 30 * time.Second
	}
	if p.interval == 0 {
		p.interval = time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	for ctx.Err() == nil {
		if p.check(ctx, address) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(p.interval):
		}
	}
	return false
}

func (p previewReadiness) check(ctx context.Context, address string) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return false
	}
	// Inspect the first response only. Never follow a redirect to prove readiness.
	resp, err := p.transport.RoundTrip(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusFound {
		location, err := resp.Location()
		return err == nil && location.Scheme == "https" && location.User == nil &&
			location.Host == req.URL.Host && location.EscapedPath() == "/app/auth/authorize"
	}
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}
