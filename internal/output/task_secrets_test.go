package output

import (
	"strings"
	"testing"
)

func TestTaskCredentialsAndApprovalsStayOutOfDiagnostics(t *testing.T) {
	secret := "secret-sentinel"
	for _, input := range []string{
		`{"token":"secret-sentinel","grant_id":"secret-sentinel","intent_id":"secret-sentinel"}`,
		`PFLY_API_TOKEN=secret-sentinel TAKEOFF_API_TOKEN='secret-sentinel' R2WARE_PUBLISH_INTENT="secret-sentinel"`,
		"X-R2ware-Publish-Intent: secret-sentinel\n",
		"https://example.invalid/?grant_id=secret-sentinel&intent_id=secret-sentinel",
		"task_" + strings.Repeat("x", 32) + secret,
		"host_" + strings.Repeat("x", 43) + secret,
		`{"hosting_token":"secret-sentinel"}`,
	} {
		if r := Redact(input); strings.Contains(r, secret) || !strings.Contains(r, RedactedPlaceholder) {
			t.Fatal("task credential was not redacted")
		}
	}
	const id = "8527b745-d856-43de-bff2-226e4bfab4b2"
	if Redact("upload_id="+id) != "upload_id="+id || RedactWithSecrets("acquired "+id, id) != "acquired "+RedactedPlaceholder {
		t.Fatal("recovery IDs must remain usable and private IDs must be redacted")
	}
	t.Setenv("PFLY_API_TOKEN", secret)
	if Redact("response: "+secret) != "response: "+RedactedPlaceholder {
		t.Fatal("ambient token exposed")
	}
}

func TestOpaqueCredentialsAreRedactedBeforePartialPatterns(t *testing.T) {
	const token = "leading;trailing-material"
	if got := RedactWithSecrets("PFLY_API_TOKEN="+token, token); strings.Contains(got, "trailing") {
		t.Fatal("token fragment in notice")
	}
	got := redactAny(map[string]any{"outcome": map[string]any{"grant_id": "private", "upload_id": "public"}})
	items := got.(map[string]any)["outcome"].(map[string]any)
	if items["upload_id"] != "public" || items["grant_id"] != RedactedPlaceholder {
		t.Fatal("incorrect ID redaction")
	}
}
