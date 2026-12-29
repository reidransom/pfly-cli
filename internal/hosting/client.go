// Package hosting reads exact Dash destinations and records upload evidence.
// These operations never execute project code or follow redirects.
package hosting

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/reidransom/pfly-cli/internal/auth"
)

var (
	ErrPreviewNotFound = errors.New("named preview not found")
	errDestination     = errors.New("could not verify the exact hosting destination")
	errResponse        = errors.New("could not verify the Dash response")
)

type Client struct {
	Origin, Site string
	Token        string            `json:"-"`
	Transport    http.RoundTripper `json:"-"`
}

type Source struct {
	Commit       string `json:"commit"`
	SourceBranch string `json:"source_branch,omitempty"`
}

type Selection struct {
	Version    int     `json:"version"`
	Site       string  `json:"site"`
	Branch     string  `json:"branch"`
	Name       string  `json:"name"`
	URL        string  `json:"url"`
	Generation int64   `json:"generation"`
	ReleaseID  *int64  `json:"release_id"`
	UploadID   string  `json:"upload_id,omitempty"`
	State      string  `json:"state"`
	Source     *Source `json:"source"`
}

func (c Client) Selection(ctx context.Context, branch string) (Selection, error) {
	if !ValidBranch(branch) {
		return Selection{}, errDestination
	}
	s, err := c.snapshot(ctx, "selection?branch="+branch, nil)
	if err == nil && s.Branch != branch {
		return Selection{}, errDestination
	}
	return s, err
}

func (c Client) Preview(ctx context.Context, name string, create bool) (Selection, error) {
	if !ValidPreviewName(c.Site, name) {
		return Selection{}, errDestination
	}
	var body []byte
	if create {
		body = []byte(`{"version":1}`)
	}
	s, err := c.snapshot(ctx, "previews/"+name, body)
	if err == nil && s.Name != name {
		return Selection{}, errDestination
	}
	return s, err
}

func (c Client) Record(ctx context.Context, destination Selection, uploadID, commit, sourceBranch string) error {
	if !destination.valid(c.Site) || destination.State != "ready" || !ValidUploadID(uploadID) ||
		!ValidCommit(commit) || !safeBranch(sourceBranch) {
		return errDestination
	}
	var branch *string
	if sourceBranch != "" {
		branch = &sourceBranch
	}
	body, err := json.Marshal(map[string]any{
		"version": 1, "branch": destination.Branch, "upload_id": uploadID,
		"commit": commit, "source_branch": branch, "url": destination.URL, "generation": destination.Generation,
	})
	if err != nil {
		return errDestination
	}
	raw, err := c.request(ctx, "source", body)
	if err != nil {
		return err
	}
	var version int
	var id string
	if !object(raw, map[string]any{"version": &version, "upload_id": &id}) || version != 1 || id != uploadID {
		return errResponse
	}
	return nil
}

func (c Client) request(ctx context.Context, path string, body []byte) ([]byte, error) {
	if !auth.ValidDashOrigin(c.Origin) || !auth.ValidRepositoryPath("/git/"+c.Site+".git") || !auth.ValidHostingToken(c.Token) {
		return nil, errDestination
	}
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Origin+"/api/v1/sites/"+c.Site+"/external/"+path, bytes.NewReader(body))
	if err != nil {
		return nil, errDestination
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("X-Website-Protocol-Version", "1")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := http.Client{Transport: c.Transport, Timeout: 20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errResponse
	}
	defer res.Body.Close()
	const limit = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(raw) > limit || !utf8.Valid(raw) {
		return nil, errResponse
	}
	switch res.StatusCode {
	case http.StatusOK, http.StatusCreated:
		return raw, nil
	case http.StatusNotFound:
		var result struct{ Error struct{ Code string } }
		if method == http.MethodGet && json.Unmarshal(raw, &result) == nil && result.Error.Code == "preview_not_found" {
			return nil, ErrPreviewNotFound
		}
	case http.StatusUnauthorized:
		return nil, auth.ErrSignedOut
	case http.StatusForbidden:
		return nil, errors.New("you do not have permission to publish this website")
	case http.StatusConflict:
		return nil, errors.New("hosting destination changed or is unavailable; check pfly status")
	}
	return nil, errResponse
}
