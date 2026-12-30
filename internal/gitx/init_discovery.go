package gitx

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
)

// ls-remote asks upload-pack, and Git push ignores unknown capabilities.
// Discover the guarded receive-pack service with Git's own credential.
func (c *Client) supportsGuardedInit(ctx context.Context, stage, base string) bool {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	credentials, err := c.runner.Run(ctx, execx.Spec{
		Name: c.gitPath, Dir: stage, Env: c.env, Args: []string{"credential", "fill"},
		ExtraEnv: []string{"GIT_TERMINAL_PROMPT=0"}, CaptureLimit: 64 * 1024,
		Stdin: strings.NewReader("url=" + base + "\n\n"),
	})
	if err != nil || credentials.StdoutTruncated {
		return false
	}
	var username, password string
	for line := range strings.SplitSeq(credentials.Stdout, "\n") {
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "username":
			username = value
		case "password":
			password = value
		}
	}
	if username == "" || password == "" {
		return false
	}
	ca, set := execx.EnvValue(c.env, "GIT_SSL_CAINFO")
	if !set {
		config, err := c.execGit(ctx, stage, "config", "--path", "--get-urlmatch", "http.sslCAInfo", base)
		if err != nil && config.ExitCode != 1 {
			return false
		}
		ca = strings.TrimSuffix(config.Stdout, "\n")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	defer transport.CloseIdleConnections()
	if ca != "" {
		pem, err := os.ReadFile(ca)
		roots := x509.NewCertPool()
		if err != nil || !roots.AppendCertsFromPEM(pem) {
			return false
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/info/refs?service=git-receive-pack", nil)
	if err != nil {
		return false
	}
	req.SetBasicAuth(username, password)
	// A single round trip cannot follow a redirect to ordinary receive-pack.
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK && resp.Header.Get("Content-Type") == "application/x-git-receive-pack-advertisement" && guardedAdvertisement(resp.Body)
}

// A v0 advertisement puts capabilities only after the first ref's NUL.
// On an empty repository that ref is the synthetic capabilities^{}.
func guardedAdvertisement(r io.Reader) bool {
	var header [4]byte
	packet := func() string {
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return ""
		}
		size, err := strconv.ParseUint(string(header[:]), 16, 16)
		if err != nil || size <= 4 || size > 65520 {
			return ""
		}
		data := make([]byte, size-4)
		if _, err := io.ReadFull(r, data); err != nil {
			return ""
		}
		return strings.TrimSuffix(string(data), "\n")
	}
	if packet() != "# service=git-receive-pack" {
		return false
	}
	if _, err := io.ReadFull(r, header[:]); err != nil || string(header[:]) != "0000" {
		return false
	}
	ref, caps, ok := strings.Cut(packet(), "\x00")
	if !ok || ref != strings.Repeat("0", 40)+" capabilities^{}" && ref != strings.Repeat("0", 64)+" capabilities^{}" {
		return false
	}
	var atomic, options, guarded bool
	for capability := range strings.SplitSeq(caps, " ") {
		switch capability {
		case "atomic":
			atomic = true
		case "push-options":
			options = true
		case "walgit-require-empty":
			guarded = true
		}
	}
	_, err := io.ReadFull(r, header[:])
	return atomic && options && guarded && err == nil && string(header[:]) == "0000"
}
