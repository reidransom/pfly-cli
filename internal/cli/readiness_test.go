package cli

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
)

type previewTLS struct {
	probe      previewReadiness
	address    string
	handshakes atomic.Int32
	requests   atomic.Int32
}

func newPreviewTLS(t *testing.T, mode string) *previewTLS {
	t.Helper()
	const host = "client.site.example.org"
	certName := host
	if mode == "mismatch" {
		certName = "other.site.example.org"
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{certName}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		t.Fatal(err)
	}
	edge := new(previewTLS)
	server := httptest.NewUnstartedServer(nil)
	port := server.Listener.Addr().(*net.TCPAddr).Port
	authority := net.JoinHostPort(host, strconv.Itoa(port))
	edge.address = "https://" + authority + "/blog/"
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.TLS = &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private}},
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			if hello.ServerName != host {
				t.Errorf("wrong SNI: %s", hello.ServerName)
			}
			if edge.handshakes.Add(1) == 1 && mode == "delayed" {
				return nil, errors.New("certificate still issuing")
			}
			return nil, nil
		},
	}
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		edge.requests.Add(1)
		if r.Method != "GET" || r.Host != authority || r.RequestURI != "/blog/" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Proxy-Authorization") != "" {
			t.Errorf("unexpected preview request %s %s %s", r.Method, r.Host, r.RequestURI)
		}
		switch mode {
		case "protected":
			http.Redirect(w, r, "/app/auth/authorize?next=/blog/", http.StatusFound)
		case "foreign":
			http.Redirect(w, r, "https://other.example.org/app/auth/authorize", http.StatusFound)
		case "wrong path":
			http.Redirect(w, r, "/login", http.StatusFound)
		case "wrong status":
			http.Redirect(w, r, "/app/auth/authorize", http.StatusMovedPermanently)
		case "missing":
			w.WriteHeader(http.StatusNotFound)
		case "timeout":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	server.StartTLS()
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	if mode != "untrusted" {
		roots.AddCert(server.Certificate())
	}
	// Resolve only this test name to loopback. Keep the original host for
	// Go's normal SNI, certificate verification and Host header.
	edge.probe = previewReadiness{timeout: 250 * time.Millisecond, interval: 20 * time.Millisecond, transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr != authority {
				t.Errorf("unexpected dial: %s", addr)
			}
			if mode == "dns" || addr != authority {
				return nil, &net.DNSError{Name: addr, IsNotFound: true}
			}
			return new(net.Dialer).DialContext(ctx, network, server.Listener.Addr().String())
		},
	}}
	return edge
}

func TestReadinessResponses(t *testing.T) {
	for _, mode := range []string{"protected", "wrong status", "foreign", "wrong path", "missing", "untrusted", "dns"} {
		t.Run(mode, func(t *testing.T) {
			edge := newPreviewTLS(t, mode)
			defer edge.probe.transport.CloseIdleConnections()
			if edge.probe.check(t.Context(), edge.address) != (mode == "protected") {
				t.Fatal("incorrect readiness")
			}
			if mode != "dns" && mode != "untrusted" && edge.requests.Load() != 1 {
				t.Fatal("missing probe or followed redirect")
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			before := edge.handshakes.Load()
			if edge.probe.wait(ctx, edge.address) || edge.handshakes.Load() != before {
				t.Fatal("ignored cancellation")
			}
		})
	}
}

func TestShareReadiness(t *testing.T) {
	for _, failedBuild := range []bool{false, true} {
		for _, mode := range []string{"delayed", "timeout", "mismatch"} {
			t.Run(fmt.Sprintf("%s/failedBuild=%t", mode, failedBuild), func(t *testing.T) {
				f := newDeployFixtureTLS(t, "main", mode)
				created := f.requireProvision()
				if failedBuild {
					f.mode = "build failure"
					code, got := f.command("share", "--name", "client")
					if code == 0 || !*created || got.Deploy != "failed" || f.preview.ReleaseID != nil || f.edge.handshakes.Load() != 0 {
						t.Fatalf("expected empty provisioned preview: %+v", got)
					}
					f.mode, f.phases = "", nil
				}
				code, got := f.command("share", "--name", "client")
				ready := mode == "delayed"
				if !*created || (code == 0) != ready || got.Deploy != "succeeded" || got.HTTPSReady == nil || *got.HTTPSReady != ready || got.UploadID != statusUpload || got.URL != f.preview.URL {
					t.Fatalf("incorrect selection/readiness: %+v %+v", got, got.Error)
				}
				if !ready && (got.Error.Code != "https_not_ready" || !strings.Contains(got.Recovery, "pfly status --upload "+statusUpload) || !strings.Contains(got.Recovery, "pfly status --name client")) {
					t.Fatalf("missing recovery: %+v", got)
				}
				// HTTP retries can reuse the same TLS connection after a 503.
				handshakes, requests := f.edge.handshakes.Load(), f.edge.requests.Load()
				if mode == "timeout" && requests < 2 || mode != "timeout" && handshakes < 2 || (mode == "mismatch") != (requests == 0) {
					t.Fatalf("unexpected attempts: %d handshakes, %d requests", handshakes, requests)
				}
				f.takeoff = func(s execx.Spec) execx.Result {
					if !slices.Contains(s.Args, "site-status") || !slices.Contains(s.Args, statusUpload) {
						t.Fatalf("unexpected inspection %s", s.Args)
					}
					return execx.Result{Stdout: fmt.Sprintf(`{"outcome":{"upload_id":%q,"branch":"p-client","operation_id":%q,"state":"committed","result":"succeeded"}}`, statusUpload, statusOperation)}
				}
				status := f.status("--upload", statusUpload, "--name", "client")
				if status.SharedPreview == nil || status.SharedPreview.UploadID != statusUpload || status.Outcome == nil || status.Outcome.Result != "succeeded" || f.transfers != 1 || f.preview.Generation != 1 || f.live.Generation != 0 || !slices.Equal(f.phases, []string{"prepare", "build", "upload", "source", "finalize"}) {
					t.Fatalf("wrong selection or repeated deployment: %+v %s", status, f.phases)
				}
			})
		}
	}
}

func TestShareReadinessHuman(t *testing.T) {
	f := newDeployFixtureTLS(t, "client", "timeout")
	code, out, diag := f.invoke("share")
	if code == 0 || !strings.Contains(out, "release has been selected") || strings.Contains(out, "is ready") || !strings.Contains(out, f.preview.URL) || !strings.Contains(diag, "could not verify HTTPS") || !strings.Contains(diag, "pfly status --upload "+statusUpload) || !strings.Contains(diag, "pfly status --name client") || f.transfers != 1 {
		t.Fatalf("incorrect readiness warning %d %s %s", code, out, diag)
	}
	before := f.edge.requests.Load()
	code, out, diag = f.invoke("share")
	if code != 0 || !strings.Contains(out, "has been updated") || strings.Contains(out, "is ready") || f.edge.requests.Load() != before || f.transfers != 2 {
		t.Fatalf("incorrect update %d %s %s", code, out, diag)
	}
}
