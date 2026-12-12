package output

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	t.Setenv("DASH_API_TOKEN", "live-dash-secret-999")

	tests := []struct {
		name      string
		input     string
		wantSub   []string
		forbidSub []string
	}{
		{
			name:      "authorization bearer header",
			input:     "GET /api HTTP/1.1\nAuthorization: Bearer eyJhbGciOiJIUzI1NiJ9.secret\nHost: r2ware.dev",
			wantSub:   []string{"Authorization: Bearer [REDACTED]", "Host: r2ware.dev"},
			forbidSub: []string{"eyJhbGciOiJIUzI1NiJ9.secret"},
		},
		{
			name:      "lowercase bearer header in json",
			input:     `{"authorization": "bearer tok_12345"}`,
			wantSub:   []string{`"authorization": "bearer [REDACTED]"`},
			forbidSub: []string{"tok_12345"},
		},
		{
			name:      "git credential password line",
			input:     "protocol=https\nhost=r2ware.dev\nusername=git\npassword=my secret pass\n\n",
			wantSub:   []string{"username=git", "password=[REDACTED]"},
			forbidSub: []string{"my secret pass"},
		},
		{
			name:      "inline password parameter",
			input:     `failed connect user=reid password=topsecret&retry=1 password="quoted secret" password='single secret'`,
			wantSub:   []string{"user=reid", "password=[REDACTED]&retry=1", `password="[REDACTED]"`, `password='[REDACTED]'`},
			forbidSub: []string{"topsecret", "quoted secret", "single secret"},
		},
		{
			name:      "r2ware token prefixes",
			input:     "tokens: r2g_abc123 r2r_def.456 r2d_ghi-789 r2a_jkl_000",
			wantSub:   []string{"tokens: [REDACTED] [REDACTED] [REDACTED] [REDACTED]"},
			forbidSub: []string{"r2g_abc123", "r2r_def.456", "r2d_ghi-789", "r2a_jkl_000"},
		},
		{
			name:      "dash git token prefixes",
			input:     "tokens: gitat_abc123 gitr_def.456 gitd_ghi-789 gitk_jkl_000",
			wantSub:   []string{"tokens: [REDACTED] [REDACTED] [REDACTED] [REDACTED]"},
			forbidSub: []string{"gitat_abc123", "gitr_def.456", "gitd_ghi-789", "gitk_jkl_000"},
		},
		{
			name:      "DASH_API_TOKEN key value and env value",
			input:     `DASH_API_TOKEN="quoted_val" and leaked live-dash-secret-999 and DASH_API_TOKEN=bare_val`,
			wantSub:   []string{`DASH_API_TOKEN="[REDACTED]"`, "leaked [REDACTED]", "DASH_API_TOKEN=[REDACTED]"},
			forbidSub: []string{"quoted_val", "live-dash-secret-999", "bare_val"},
		},
		{
			name:      "ordinary text preserved",
			input:     "Local Preview: http://127.0.0.1:4000\nYour Live Website has not changed.",
			wantSub:   []string{"Local Preview: http://127.0.0.1:4000", "Your Live Website has not changed."},
			forbidSub: []string{"[REDACTED]"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Redact(tc.input)
			for _, want := range tc.wantSub {
				if !strings.Contains(got, want) {
					t.Errorf("Redact(%q) = %q; want substring %q", tc.input, got, want)
				}
			}
			for _, forbid := range tc.forbidSub {
				if strings.Contains(got, forbid) {
					t.Errorf("Redact(%q) = %q; must not contain %q", tc.input, got, forbid)
				}
			}
		})
	}
}

func TestPrinterHumanDefaultAndVerbose(t *testing.T) {
	var stdout, stderr bytes.Buffer
	p := New(Options{
		Stdout:  &stdout,
		Stderr:  &stderr,
		JSON:    false,
		Verbose: false,
	})

	p.Step("Preparing your website workspace")
	p.Line("Local Preview: http://127.0.0.1:4000")
	p.Verbosef("running git with token r2g_secret123")

	wantOut := "✓ Preparing your website workspace\nLocal Preview: http://127.0.0.1:4000\n"
	if stdout.String() != wantOut {
		t.Fatalf("stdout = %q, want %q", stdout.String(), wantOut)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty when verbose=false", stderr.String())
	}

	// Now with verbose enabled.
	stdout.Reset()
	stderr.Reset()
	vp := New(Options{
		Stdout:  &stdout,
		Stderr:  &stderr,
		JSON:    false,
		Verbose: true,
	})
	vp.Step("Starting Local Preview")
	vp.Verbosef("Authorization: Bearer r2g_supersecret")

	if stdout.String() != "✓ Starting Local Preview\n" {
		t.Fatalf("stdout = %q, want single step line", stdout.String())
	}
	if !strings.Contains(stderr.String(), "[verbose] Authorization: Bearer [REDACTED]") {
		t.Fatalf("stderr = %q, expected redacted verbose line", stderr.String())
	}
	if strings.Contains(stderr.String(), "r2g_supersecret") {
		t.Fatalf("stderr leaked secret: %q", stderr.String())
	}
}

func TestPrinterJSONAndVerboseKeepsStdoutClean(t *testing.T) {
	var stdout, stderr bytes.Buffer
	p := New(Options{
		Stdout:  &stdout,
		Stderr:  &stderr,
		JSON:    true,
		Verbose: true,
	})

	// Step and Line must not pollute stdout in JSON mode.
	p.Step("Preparing your website workspace")
	p.Line("Local Preview: http://127.0.0.1:4000")
	p.Verbosef("exec mise run preview with password=mysecret")

	type previewPayload struct {
		Workspace          string `json:"workspace"`
		Branch             string `json:"branch"`
		LocalPreviewURL    string `json:"local_preview_url"`
		LiveWebsiteChanged bool   `json:"live_website_changed"`
		Diagnostic         string `json:"diagnostic"`
	}

	err := p.SuccessJSON("open", previewPayload{
		Workspace:          "/home/reid/Sites/expfly",
		Branch:             "preview",
		LocalPreviewURL:    "http://127.0.0.1:4000",
		LiveWebsiteChanged: false,
		Diagnostic:         "token r2d_leaked123",
	})
	if err != nil {
		t.Fatalf("SuccessJSON returned error: %v", err)
	}

	// Stdout must parse as exactly one valid JSON object.
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 JSON line on stdout, got %d: %q", len(lines), stdout.String())
	}

	var decoded map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &decoded); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\nraw: %q", err, stdout.String())
	}
	if decoded["ok"] != true {
		t.Errorf("ok = %v, want true", decoded["ok"])
	}
	if decoded["command"] != "open" {
		t.Errorf("command = %v, want open", decoded["command"])
	}
	if decoded["workspace"] != "/home/reid/Sites/expfly" {
		t.Errorf("workspace = %v", decoded["workspace"])
	}
	if decoded["live_website_changed"] != false {
		t.Errorf("live_website_changed = %v, want false", decoded["live_website_changed"])
	}
	if decoded["diagnostic"] != "token [REDACTED]" {
		t.Errorf("diagnostic = %v, want redacted token", decoded["diagnostic"])
	}

	// Verbose diagnostics must go to stderr, redacted.
	if !strings.Contains(stderr.String(), "[verbose] exec mise run preview with password=[REDACTED]") {
		t.Errorf("stderr = %q, want redacted verbose line", stderr.String())
	}
	if strings.Contains(stderr.String(), "mysecret") {
		t.Errorf("stderr leaked password: %q", stderr.String())
	}
}

func TestPrinterErrorEnvelopes(t *testing.T) {
	t.Run("json error", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		p := New(Options{Stdout: &stdout, Stderr: &stderr, JSON: true})

		if err := p.Error("preview", "preview_failed", "Could not start Local Preview.", "stderr: password=shh"); err != nil {
			t.Fatalf("Error() returned %v", err)
		}
		if stderr.Len() != 0 {
			t.Fatalf("stderr should be empty in JSON error mode, got %q", stderr.String())
		}

		var env ErrorEnvelope
		if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
			t.Fatalf("invalid error JSON: %v\nraw: %q", err, stdout.String())
		}
		if env.OK {
			t.Errorf("env.OK = true, want false")
		}
		if env.Command != "preview" {
			t.Errorf("env.Command = %q, want preview", env.Command)
		}
		if env.Error.Code != "preview_failed" {
			t.Errorf("env.Error.Code = %q, want preview_failed", env.Error.Code)
		}
		if env.Error.Message != "Could not start Local Preview." {
			t.Errorf("env.Error.Message = %q", env.Error.Message)
		}
		if env.Error.Details != "stderr: password=[REDACTED]" {
			t.Errorf("env.Error.Details = %q, want redacted details", env.Error.Details)
		}
	})

	t.Run("human error", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		p := New(Options{Stdout: &stdout, Stderr: &stderr, JSON: false})

		if err := p.Error("preview", "preview_failed", "Could not start Local Preview.", "Authorization: Bearer r2a_secret"); err != nil {
			t.Fatalf("Error() returned %v", err)
		}
		if stdout.Len() != 0 {
			t.Fatalf("stdout should be empty in human error mode, got %q", stdout.String())
		}
		got := stderr.String()
		if !strings.Contains(got, "Error: Could not start Local Preview.") {
			t.Errorf("stderr missing message: %q", got)
		}
		if !strings.Contains(got, "Authorization: Bearer [REDACTED]") {
			t.Errorf("stderr missing redacted details: %q", got)
		}
		if strings.Contains(got, "r2a_secret") {
			t.Errorf("stderr leaked token: %q", got)
		}
	})
}

func TestRedactDeploymentDiagnostics(t *testing.T) {
	got := Redact("Authorization: Basic private-1\nhttps://git:private-2@site.test/?token=private-3&device_code=private-4")
	if strings.Contains(got, "private-") || strings.Count(got, RedactedPlaceholder) != 4 {
		t.Fatalf("unsafe diagnostics %q", got)
	}
}
