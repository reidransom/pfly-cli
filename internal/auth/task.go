package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/reidransom/pfly-cli/internal/execx"
)

const taskOutputLimit = 64 * 1024

var (
	ErrTaskSignedOut   = errors.New("not signed in to the Git credential helper")
	ErrTaskDenied      = errors.New("task credential request denied")
	ErrTaskUnavailable = errors.New("Git credential helper unavailable")
	ErrTaskUnknown     = errors.New("task credential exchange outcome unknown")
	errTaskRequest     = errors.New("invalid task credential request")
)

// TaskRequest describes one status read or one verified deployment. Only a
// one-time live approval supplies IntentID. Only status can select an upload.
type TaskRequest struct {
	Task           string `json:"task"`
	RepositoryPath string `json:"repository_path"`
	Branch         string `json:"branch,omitempty"`
	Revision       string `json:"revision,omitempty"`
	Environment    string `json:"environment,omitempty"`
	TargetURL      string `json:"target_url,omitempty"`
	IntentID       string `json:"intent_id,omitempty"`
	UploadID       string `json:"upload_id,omitempty"`
}

// TaskGrant is private to one invocation. Never save it in account or review data.
type TaskGrant struct {
	Token     string `json:"-"`
	GrantID   string `json:"-"`
	ExpiresAt int64  `json:"-"` // Unix seconds
}

// TaskConfirmation binds the helper's grant to the upload returned by the task.
type TaskConfirmation struct {
	GrantID        string `json:"grant_id"`
	UploadID       string `json:"upload_id"`
	RepositoryPath string `json:"repository_path"`
	Branch         string `json:"branch"`
	Revision       string `json:"revision"`
}

// TaskToken makes one non-interactive exchange. Even a malformed or lost
// response may have spent a one-time approval.
func (m *Manager) TaskToken(ctx context.Context, origin string, req TaskRequest) (TaskGrant, error) {
	maxLifetime := req.maxLifetime()
	if maxLifetime == 0 {
		return TaskGrant{}, errTaskRequest
	}
	raw, err := m.taskExchange(ctx, origin, "task-token", req)
	if err != nil {
		return TaskGrant{}, err
	}
	return parseTaskGrant(raw, m.now(), maxLifetime)
}

// ConfirmTask asks the helper to confirm exactly one verified transfer.
func (m *Manager) ConfirmTask(ctx context.Context, origin string, req TaskConfirmation) error {
	if !ValidRepositoryPath(req.RepositoryPath) || !ValidTaskRevision(req.Branch, req.Revision) ||
		!ValidTaskID(req.GrantID) || !ValidTaskID(req.UploadID) {
		return errTaskRequest
	}
	raw, err := m.taskExchange(ctx, origin, "confirm-task", req)
	if err == nil && raw != "" {
		return ErrTaskUnknown
	}
	return err
}

func (m *Manager) taskExchange(ctx context.Context, origin, command string, req any) (string, error) {
	if !ValidTaskOrigin(origin) {
		return "", ErrInvalidOrigin
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	input, err := json.Marshal(req)
	if err != nil {
		return "", errTaskRequest
	}
	env := execx.MergeEnv(m.effectiveEnv(), envNoBrowser+"=1")
	env = slices.DeleteFunc(env, func(entry string) bool {
		return strings.HasPrefix(entry, "PFLY_") || strings.HasPrefix(entry, "R2WARE_PUBLISH_INTENT=") ||
			strings.HasPrefix(entry, "TAKEOFF_API_TOKEN=") || strings.HasPrefix(entry, "DASH_API_TOKEN=")
	})
	helper, err := m.lookPath(credentialHelperBinary, env)
	if err != nil || helper == "" {
		return "", ErrTaskUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := m.runner.Run(ctx, execx.Spec{
		Name: helper, Args: []string{command, "--json", origin}, Env: env,
		Stdin: bytes.NewReader(input), CaptureLimit: taskOutputLimit,
	})
	if ctx.Err() != nil {
		return "", errors.Join(ErrTaskUnknown, ctx.Err())
	}
	// Never forward untrusted helper output or subprocess errors. Unless the
	// helper reports a definite failure, a mutation might have committed.
	if err != nil || res.ExitCode != 0 {
		if !res.StderrTruncated {
			switch strings.TrimSpace(res.Stderr) {
			case "r2ware: not signed in":
				return "", ErrTaskSignedOut
			case "r2ware: task exchange denied":
				return "", ErrTaskDenied
			}
		}
		return "", ErrTaskUnknown
	}
	if res.StdoutTruncated || len(res.Stdout) > taskOutputLimit {
		return "", ErrTaskUnknown
	}
	return res.Stdout, nil
}

// Consume each exact key once. Struct unmarshalling would also accept case
// aliases, duplicate fields and partial data.
func parseTaskGrant(raw string, now time.Time, maxLifetime time.Duration) (TaskGrant, error) {
	d := json.NewDecoder(strings.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return TaskGrant{}, ErrTaskUnknown
	}
	var grant TaskGrant
	fields := map[string]any{"token": &grant.Token, "grant_id": &grant.GrantID, "expires_at": &grant.ExpiresAt}
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] == nil || d.Decode(fields[name]) != nil {
			return TaskGrant{}, ErrTaskUnknown
		}
		delete(fields, name)
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') || len(fields) != 0 || d.Decode(new(any)) != io.EOF ||
		!ValidTaskID(grant.GrantID) || !ValidTaskToken(grant.Token) ||
		grant.ExpiresAt <= now.Unix() || grant.ExpiresAt > now.Add(maxLifetime).Unix() {
		return TaskGrant{}, ErrTaskUnknown
	}
	return grant, nil
}

// ValidTaskToken accepts an opaque task bearer and rejects known Git credentials.
func ValidTaskToken(token string) bool {
	if len(token) == 0 || len(token) > 4096 {
		return false
	}
	for i := 0; i < len(token); i++ {
		if token[i] < '!' || token[i] > '~' {
			return false
		}
	}
	// Task tokens are opaque. Refuse known Git and session credentials.
	for _, prefix := range []string{"gitat_", "gitr_", "gitk_", "gitd_", "sess_"} {
		if strings.HasPrefix(token, prefix) {
			return false
		}
	}
	return true
}
