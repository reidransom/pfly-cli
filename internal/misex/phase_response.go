package misex

import (
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/output"
)

var (
	manifestID   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	diagnosticID = regexp.MustCompile(`\b(upload_id|operation_id|manifest_id)"?[ \t]*[:=][ \t]*"?([0-9a-f-]+)(?:["\s,;}]|$)`)
)

// Phase replies are flat objects of exact, unique string keys. Consume them
// incrementally so a complete identifier survives a lost response even when
// the closing delimiter never arrives. Partial replies cannot authorize work.
func phaseFields(raw string, secrets []string) (map[string]string, bool) {
	d := json.NewDecoder(strings.NewReader(raw))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return nil, false
	}
	fields := make(map[string]string)
	valid := utf8.ValidString(raw)
	for d.More() {
		name, err := d.Token()
		key, ok := name.(string)
		if err != nil || !ok {
			return fields, false
		}
		_, duplicate := fields[key]
		fields[key] = ""
		var encoded json.RawMessage
		if err := d.Decode(&encoded); err != nil {
			return fields, false
		}
		var value string
		if duplicate || json.Unmarshal(encoded, &value) != nil || value == "" || output.RedactWithSecrets(value, secrets...) != value {
			valid = false
			continue
		}
		fields[key] = value
	}
	end, err := d.Token()
	return fields, valid && err == nil && end == json.Delim('}') && d.Decode(new(any)) == io.EOF
}

// Bounded stderr may contain diagnostic IDs if the task failed before writing
// its JSON reply. They are solely for inspection, never confirmation. Exclude
// ambiguous IDs and never associate another transfer with the original one.
func recoveryIDs(original string, fields map[string]string, stderr string, secrets []string) DeployResult {
	if fields == nil {
		fields = make(map[string]string)
	}
	for _, match := range diagnosticID.FindAllStringSubmatch(output.RedactWithSecrets(stderr, secrets...), -1) {
		key, id := match[1], match[2]
		if prev, seen := fields[key]; seen && prev != id {
			id = ""
		}
		fields[key] = id
	}
	result := DeployResult{UploadID: original}
	if id, seen := fields["upload_id"]; seen {
		if !ValidUploadID(id) || (original != "" && original != id) {
			return result
		}
		result.UploadID = id
	}
	if id := fields["operation_id"]; auth.ValidTaskID(id) && id != result.UploadID {
		result.OperationID = id
	}
	if id := fields["manifest_id"]; manifestID.MatchString(id) {
		result.ManifestID = id
	}
	return result
}
