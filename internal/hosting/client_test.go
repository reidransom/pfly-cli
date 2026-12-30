package hosting

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

const (
	origin  = "https://team.r2ware.dev:8443"
	prefix  = origin + "/api/v1/sites/acme/external/"
	upload  = "01111111-1111-4111-8111-111111111111"
	rev     = "1234567890123456789012345678901234567890"
	live    = `{"version":1,"site":"acme","branch":"main","name":"","url":"https://example.org:7443/docs/","generation":0,"release_id":null,"upload_id":null,"state":"ready","source":null}`
	preview = `{"version":1,"site":"acme","branch":"review-main","name":"main","url":"https://acme-main.example.org/","generation":12,"release_id":41,"upload_id":"` + upload + `","state":"ready","source":{"commit":"` + rev + `","source_branch":"feature/new-header"}}`
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestExactSelectionAndSource(t *testing.T) {
	token := "host_" + strings.Repeat("a", 43)
	var requests int
	c := Client{Origin: origin, Site: "acme", Token: token, Transport: transport(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("X-Website-Protocol-Version") != "1" {
			t.Fatal("missing authentication or protocol version")
		}
		var response string
		switch r.Method + " " + r.URL.String() {
		case "GET " + prefix + "selection?branch=main":
			response = live
		case "GET " + prefix + "previews/main":
			response = preview
		case "POST " + prefix + "previews/main":
			b, _ := io.ReadAll(r.Body)
			if string(b) != `{"version":1}` {
				t.Fatal("incorrect provisioning request")
			}
			response = preview
		case "POST " + prefix + "source":
			var fields map[string]any
			if json.NewDecoder(r.Body).Decode(&fields) != nil || len(fields) != 7 || fields["upload_id"] != upload || fields["commit"] != rev || fields["branch"] != "main" || fields["url"] != "https://example.org:7443/docs/" || fields["generation"] != float64(0) {
				t.Fatal("wrong destination pin")
			}
			if v, ok := fields["source_branch"]; !ok || v != nil {
				t.Fatal("invented detached source")
			}
			response = `{"version":1,"upload_id":"` + upload + `"}`
		default:
			t.Fatal("unexpected request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
	})}
	s, err := c.Selection(t.Context(), "main")
	if err != nil || s.ReleaseID != nil || s.Source != nil {
		t.Fatal(err)
	}
	if err := c.Record(t.Context(), s, upload, rev, ""); err != nil {
		t.Fatal(err)
	}
	for _, create := range []bool{false, true} {
		s, err := c.Preview(t.Context(), "main", create)
		if err != nil || s.Branch != "review-main" || *s.ReleaseID != 41 || s.Source.SourceBranch != "feature/new-header" {
			t.Fatal(err)
		}
	}
	if requests != 4 {
		t.Fatal("unexpected request count")
	}
}

func TestPreviewSiteLabel(t *testing.T) {
	for _, site := range []string{"1", strings.Repeat("a", 63)} {
		name := strings.Repeat("b", 32)
		dest := Selection{Version: 1, Site: site, Name: name, Branch: "p-key", State: "ready", URL: "https://" + name + "." + site + ".example.org:8443/blog/"}
		if !ValidPreviewName(site, name) || !dest.valid(site) {
			t.Fatalf("rejected independent labels: %+v", dest)
		}
	}
	for _, site := range []string{"", "demo-", "-demo", "Demo", "a_b", strings.Repeat("a", 64)} {
		if ValidPreviewName(site, "client") {
			t.Fatalf("accepted site %q", site)
		}
	}
	for _, name := range []string{"live", "1", "demo-", "-demo", "Demo", "a_b", strings.Repeat("a", 33)} {
		if ValidPreviewName("site", name) {
			t.Fatalf("accepted preview %q", name)
		}
	}
}

func TestPreviewNeverFallsBackOrFollowsRedirects(t *testing.T) {
	token := "host_" + strings.Repeat("b", 43)
	for _, tc := range []struct {
		status int
		body   string
	}{
		{200, live}, {200, strings.Replace(preview, "review-main", "main", 1)}, {200, strings.Replace(preview, `"name":"main"`, `"name":"other"`, 1)},
		{200, strings.Replace(preview, "acme-main", "main.demo-", 1)},
		{200, strings.Replace(preview, "acme-main", strings.Repeat(strings.Repeat("a", 63)+".", 4)+"site", 1)},
		{200, strings.Replace(preview, "https://", "https://user@", 1)},
		{200, strings.Replace(preview, "acme", "other", 1)}, {200, strings.Replace(preview, `"generation":12`, `"generation":12,"generation":13`, 1)},
		{200, strings.Replace(preview, "feature/new-header", token, 1)}, {404, `{"error":{"code":"preview_not_found"}}`}, {307, token}, {500, token},
	} {
		calls := 0
		c := Client{Origin: origin, Site: "acme", Token: token, Transport: transport(func(r *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: tc.status, Header: http.Header{"Location": {origin + "/redirect"}}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})}
		if _, err := c.Preview(t.Context(), "main", false); err == nil || strings.Contains(err.Error(), token) || errors.Is(err, ErrPreviewNotFound) != (tc.status == 404) || calls != 1 {
			t.Fatal("unsafe preview handling")
		}
	}
}

func TestCredentialBoundary(t *testing.T) {
	c := Client{Origin: origin, Site: "acme", Token: "host_" + strings.Repeat("c", 43), Transport: transport(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected credential exposure")
		return nil, nil
	})}
	for _, name := range []string{"", "live", "feature/one", "Foo", "../main", strings.Repeat("a", 33)} {
		if _, err := c.Preview(t.Context(), name, true); err == nil {
			t.Fatal(name)
		}
	}
	for _, bad := range []string{"https://r2ware.dev.attacker.test", "https://attacker@r2ware.dev", origin + "/", "http://r2ware.dev"} {
		c.Origin = bad
		if _, err := c.Selection(t.Context(), "main"); err == nil {
			t.Fatal(bad)
		}
	}
}
