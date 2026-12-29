package hosting

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/output"
)

var (
	branchLabel = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,30}[a-z0-9])?$`)
	commitID    = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	uuid        = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)
)

// ValidBranch validates a hosting key, never a Git ref.
func ValidBranch(key string) bool { return key != "live" && branchLabel.MatchString(key) }

func ValidPreviewName(site, name string) bool {
	return ValidBranch(name) && len(site)+1+len(name) <= 63
}

func ValidUploadID(id string) bool { return uuid.MatchString(id) }
func ValidCommit(id string) bool   { return commitID.MatchString(id) }

func safeBranch(branch string) bool {
	return utf8.ValidString(branch) && strings.IndexFunc(branch, unicode.IsControl) < 0 && output.Redact(branch) == branch
}

// ValidURL allows a public mount path but not credentials, query parameters,
// traversal or an ambiguous path. Preserve the exact URL returned by Dash.
func ValidURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !auth.ValidHTTPSOrigin("https://"+u.Host) || raw != "https://"+u.Host+u.EscapedPath() ||
		!utf8.ValidString(u.Path) || strings.Contains(u.Path, `\`) || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 ||
		output.Redact(raw) != raw || output.Redact(u.Path) != u.Path {
		return false
	}
	for part := range strings.SplitSeq(u.Path, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

func (s Selection) valid(site string) bool {
	return s.Version == 1 && s.Site == site && ValidBranch(s.Branch) && ValidURL(s.URL) &&
		(s.Branch == "main") == (s.Name == "") && (s.Name == "" || ValidPreviewName(site, s.Name)) &&
		s.Generation >= 0 && (s.State == "ready" || s.State == "degraded") &&
		(s.ReleaseID == nil && s.UploadID == "" && s.Source == nil || s.ReleaseID != nil && *s.ReleaseID > 0) &&
		(s.UploadID == "" || ValidUploadID(s.UploadID)) &&
		(s.Source == nil || ValidCommit(s.Source.Commit) && safeBranch(s.Source.SourceBranch))
}

func (c Client) snapshot(ctx context.Context, path string, body []byte) (Selection, error) {
	raw, err := c.request(ctx, path, body)
	if err != nil {
		return Selection{}, err
	}
	var s Selection
	var source json.RawMessage
	var generation *int64
	var name, upload *string
	if !object(raw, map[string]any{
		"version": &s.Version, "site": &s.Site, "branch": &s.Branch, "name": &name,
		"url": &s.URL, "generation": &generation, "release_id": &s.ReleaseID, "upload_id": &upload,
		"state": &s.State, "source": &source,
	}) || name == nil || generation == nil {
		return Selection{}, errResponse
	}
	s.Name, s.Generation = *name, *generation
	if upload != nil {
		if *upload == "" {
			return Selection{}, errResponse
		}
		s.UploadID = *upload
	}
	if string(source) != "null" {
		s.Source = new(Source)
		var branch *string
		if !object(source, map[string]any{"commit": &s.Source.Commit, "source_branch": &branch}) {
			return Selection{}, errResponse
		}
		if branch != nil {
			if *branch == "" {
				return Selection{}, errResponse
			}
			s.Source.SourceBranch = *branch
		}
	}
	if !s.valid(c.Site) {
		return Selection{}, errDestination
	}
	return s, nil
}

// Consume the complete v1 shape. Missing, duplicate and case-aliased fields
// cannot substitute zero values for selection evidence.
func object(raw []byte, fields map[string]any) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] == nil || d.Decode(fields[name]) != nil {
			return false
		}
		delete(fields, name)
	}
	end, err := d.Token()
	return err == nil && end == json.Delim('}') && len(fields) == 0 && d.Decode(new(any)) == io.EOF
}
