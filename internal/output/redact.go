package output

import (
	"os"
	"regexp"
	"strings"
)

const RedactedPlaceholder = "[REDACTED]"

var (
	reURLCredentials   = regexp.MustCompile(`(?i)(https?://)[^/\s?#@]+@`)
	reURLSecret        = regexp.MustCompile(`(?i)([?&](?:access_token|refresh_token|token|api_key|device_code|client_secret|secret|signature|grant_id|intent_id)=)[^&\s"']+`)
	reAuthHeader       = regexp.MustCompile(`(?i)(authorization["']?\s*:\s*["']?(?:bearer|basic)\s+)([^\s"'\r\n]+)`)
	rePasswordLine     = regexp.MustCompile(`(?im)^([ \t]*password=)([^\r\n]*)`)
	rePasswordDoubleQ  = regexp.MustCompile(`(?i)\b(password\s*=\s*")([^"\r\n]*)(")`)
	rePasswordSingleQ  = regexp.MustCompile(`(?i)\b(password\s*=\s*')([^'\r\n]*)(')`)
	rePasswordInline   = regexp.MustCompile(`(?i)\b(password\s*=\s*)([^\s&"'\r\n]+)`)
	rePasswordJSON     = regexp.MustCompile(`(?i)("password"\s*:\s*")([^"]*)(")`)
	reR2Token          = regexp.MustCompile(`\br2[grda]_[A-Za-z0-9._-]+`)
	reDashGitToken     = regexp.MustCompile(`\bgit(?:at|r|d|k)_[A-Za-z0-9._-]+`)
	reTaskBearer       = regexp.MustCompile(`(?:host|task)_[A-Za-z0-9_-]{32,}`)
	reTaskValue        = regexp.MustCompile(`(?i)\b((?:PFLY_API_TOKEN|PFLY_GRANT_ID|TAKEOFF_API_TOKEN|R2WARE_PUBLISH_INTENT|X-R2ware-Publish-Intent|grant_id|intent_id|task_token|hosting_token|access_token|refresh_token|token)["']?\s*[:=]\s*["']?)([^\s,"';&}]+)`)
	reDashTokenDoubleQ = regexp.MustCompile(`(?m)\b(DASH_API_TOKEN\s*=\s*")([^"\r\n]*)(")`)
	reDashTokenSingleQ = regexp.MustCompile(`(?m)\b(DASH_API_TOKEN\s*=\s*')([^'\r\n]*)(')`)
	reDashTokenBare    = regexp.MustCompile(`(?m)\b(DASH_API_TOKEN\s*=\s*)([^\s"'\r\n]+)`)
)

// Redact scrubs known credential patterns and ambient secret values.
func Redact(s string) string {
	return RedactWithSecrets(s, os.Getenv("DASH_API_TOKEN"), os.Getenv("TAKEOFF_API_TOKEN"),
		os.Getenv("PFLY_API_TOKEN"), os.Getenv("R2WARE_PUBLISH_INTENT"))
}

// RedactWithSecrets scrubs known secret patterns and any explicit literal secret values from s.
func RedactWithSecrets(s string, secrets ...string) string {
	if s == "" {
		return ""
	}

	out := s
	// Match full opaque values before a pattern can cut a token at punctuation.
	for _, secret := range secrets {
		if secret != "" {
			out = strings.ReplaceAll(out, secret, RedactedPlaceholder)
		}
	}
	out = reURLCredentials.ReplaceAllString(out, "${1}"+RedactedPlaceholder+"@")
	out = reURLSecret.ReplaceAllString(out, "${1}"+RedactedPlaceholder)
	out = reAuthHeader.ReplaceAllString(out, "${1}"+RedactedPlaceholder)
	out = rePasswordLine.ReplaceAllString(out, "${1}"+RedactedPlaceholder)
	out = rePasswordDoubleQ.ReplaceAllString(out, "${1}"+RedactedPlaceholder+"${3}")
	out = rePasswordSingleQ.ReplaceAllString(out, "${1}"+RedactedPlaceholder+"${3}")
	out = rePasswordInline.ReplaceAllString(out, "${1}"+RedactedPlaceholder)
	out = rePasswordJSON.ReplaceAllString(out, "${1}"+RedactedPlaceholder+"${3}")
	out = reDashTokenDoubleQ.ReplaceAllString(out, "${1}"+RedactedPlaceholder+"${3}")
	out = reDashTokenSingleQ.ReplaceAllString(out, "${1}"+RedactedPlaceholder+"${3}")
	out = reDashTokenBare.ReplaceAllString(out, "${1}"+RedactedPlaceholder)
	out = reTaskValue.ReplaceAllString(out, "${1}"+RedactedPlaceholder)
	out = reTaskBearer.ReplaceAllString(out, RedactedPlaceholder)
	out = reR2Token.ReplaceAllString(out, RedactedPlaceholder)
	out = reDashGitToken.ReplaceAllString(out, RedactedPlaceholder)

	return out
}

func redactAny(v any) any {
	switch val := v.(type) {
	case string:
		return Redact(val)
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = redactAny(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			switch strings.ToLower(k) {
			case "token", "api_token", "grant_id", "intent_id", "hosting_token", "access_token", "refresh_token":
				out[k] = RedactedPlaceholder
			default:
				out[k] = redactAny(item)
			}
		}
		return out
	default:
		return v
	}
}
