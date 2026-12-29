package misex

import (
	"context"
	"net"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/execx"
	"github.com/reidransom/pfly-cli/internal/hosting"
	"github.com/reidransom/pfly-cli/internal/output"
)

// ManagedOptions carries one deployment's scope. Secrets are additional
// literals to redact and are never included in a task's environment.
type ManagedOptions struct {
	DeployOptions
	Token    string `json:"-"`
	Origin   string
	Site     string
	CDNURL   string
	UploadID string
	Secrets  []string `json:"-"`
}

// ValidUploadID checks the exact UUID spelling used for publication.
func ValidUploadID(id string) bool {
	return hosting.ValidUploadID(id)
}

// RunPrepare obtains the public asset prefix for this build.
func (c *Client) RunPrepare(ctx context.Context, root string, opts ManagedOptions) (string, error) {
	secrets := c.taskSecrets(opts.Token, opts.Secrets)
	res, err := c.runPhase(ctx, root, TaskDeployPrepare, opts, secrets)
	if err != nil {
		return "", err
	}
	fields, ok := phaseFields(res.Stdout, secrets)
	if !ok || len(fields) != 1 || !validCDNURL(fields["cdn_url"], secrets) {
		return "", invalidPhaseResponse(TaskDeployPrepare)
	}
	return fields["cdn_url"], nil
}

// RunBuild invokes a fresh process with deployment metadata and the prepared
// CDN prefix. No credential, hosting origin or upload selector goes to the build.
func (c *Client) RunBuild(ctx context.Context, root string, opts ManagedOptions) error {
	secrets := c.taskSecrets(opts.Token, opts.Secrets)
	if !validCDNURL(opts.CDNURL, secrets) {
		return newError(CodeDeployFailed, ErrDeployFailed, "Invalid asset URL for the build.", "")
	}
	res, err := c.runPhase(ctx, root, TaskDeployBuild, opts, secrets)
	if err == nil && output.RedactWithSecrets(res.Stdout, secrets...) != res.Stdout {
		return invalidPhaseResponse(TaskDeployBuild)
	}
	return err
}

// RunUpload returns the original transfer ID, including on interrupted
// transfers when the task has already reported it.
func (c *Client) RunUpload(ctx context.Context, root string, opts ManagedOptions) (DeployResult, error) {
	secrets := c.taskSecrets(opts.Token, opts.Secrets)
	res, err := c.runPhase(ctx, root, TaskDeployUpload, opts, secrets)
	fields, ok := phaseFields(res.Stdout, secrets)
	if err == nil && ok && len(fields) == 1 && ValidUploadID(fields["upload_id"]) {
		// Only stdout can select an upload for confirmation. Keep additional
		// diagnostic IDs for inspection if a later check or response fails.
		return recoveryIDs(fields["upload_id"], fields, res.Stderr, secrets), nil
	}
	if err == nil {
		err = invalidPhaseResponse(TaskDeployUpload)
	}
	return recoveryIDs("", fields, res.Stderr, secrets), err
}

// RunFinalize accepts success only for the original upload and exact
// destination. Failures expose only safe IDs.
func (c *Client) RunFinalize(ctx context.Context, root string, opts ManagedOptions) (DeployResult, error) {
	secrets := c.taskSecrets(opts.Token, opts.Secrets)
	if !ValidUploadID(opts.UploadID) || output.RedactWithSecrets(opts.UploadID, secrets...) != opts.UploadID {
		return DeployResult{}, newError(CodeDeployFailed, ErrDeployFailed, "Invalid upload identifier for publication.", "")
	}
	res, err := c.runPhase(ctx, root, TaskDeployFinalize, opts, secrets)
	fields, ok := phaseFields(res.Stdout, secrets)
	if err == nil && ok && len(fields) == 6 && fields["upload_id"] == opts.UploadID &&
		ValidUploadID(fields["operation_id"]) && fields["operation_id"] != opts.UploadID &&
		manifestID.MatchString(fields["manifest_id"]) && fields["branch"] == opts.Branch &&
		fields["environment"] == opts.Environment && fields["url"] == opts.TargetURL {
		return DeployResult{
			URL: fields["url"], Branch: opts.Branch, Environment: opts.Environment,
			UploadID: opts.UploadID, OperationID: fields["operation_id"], ManifestID: fields["manifest_id"],
		}, nil
	}
	if err == nil {
		err = invalidPhaseResponse(TaskDeployFinalize)
	}
	return recoveryIDs(opts.UploadID, fields, res.Stderr, secrets), err
}

func (c *Client) runPhase(ctx context.Context, root, task string, opts ManagedOptions, secrets []string) (execx.Result, error) {
	if !opts.valid(root) || !hosting.ValidBranch(opts.Branch) || !hosting.ValidCommit(opts.Revision) ||
		!hosting.ValidURL(opts.TargetURL) || opts.Timeout <= 0 {
		return execx.Result{}, newError(CodeDeployFailed, ErrDeployFailed, "Invalid deployment target or revision.", "")
	}
	if task == TaskDeployBuild {
		env := append(opts.env(), "PFLY_CDN_URL="+opts.CDNURL)
		return c.runDeployTask(ctx, root, task, opts.Timeout, env, secrets)
	}
	ctx, cancel := withOptionalTimeout(ctx, opts.Timeout)
	defer cancel()
	if ctx.Err() != nil {
		return execx.Result{}, interruptedDeploy(ctx.Err(), "")
	}
	contract, err := ReadContract(root)
	if err != nil {
		return execx.Result{}, newError(CodeDeployFailed, ErrDeployFailed, "Invalid managed website configuration.", "")
	}
	command, upload := "prepare-deploy", ""
	switch task {
	case TaskDeployUpload:
		command = "upload"
	case TaskDeployFinalize:
		command, upload = "finalize", opts.UploadID
	}
	spec, err := c.takeoff(root, contract, command, opts.Origin, opts.Site, opts.Token, opts.Branch, upload)
	if err != nil {
		return execx.Result{}, newError(CodeDeployFailed, ErrDeployFailed, err.Error(), "")
	}
	res, err := c.runner.Run(ctx, spec)
	if ctx.Err() != nil {
		return res, interruptedDeploy(ctx.Err(), "")
	}
	// Never forward raw stdout, stderr or process errors. A failed finalize
	// may have selected a release before its reply was lost.
	if res.ExitCode > 0 && task != TaskDeployFinalize {
		return res, newError(CodeDeployFailed, ErrDeployFailed, "Takeoff "+command+" failed.", "")
	}
	if err != nil || res.ExitCode != 0 || res.StdoutTruncated || res.StderrTruncated ||
		len(res.Stdout) > deployOutputLimit || len(res.Stderr) > deployOutputLimit {
		return res, invalidPhaseResponse(command)
	}
	return res, nil
}

func invalidPhaseResponse(task string) error {
	return newError(CodeDeployUnverified, ErrDeployUnverified, "Could not verify the "+task+" response.", "")
}

// The prefix is inserted verbatim in build output. Require an absolute URL,
// safe path components and canonical percent encoding, including the final /.
func validCDNURL(raw string, secrets []string) bool {
	u, err := ValidateHTTPURL(raw)
	if err != nil || u.User != nil || strings.ContainsAny(raw, "?#") ||
		output.RedactWithSecrets(raw, secrets...) != raw || output.RedactWithSecrets(u.Path, secrets...) != u.Path {
		return false
	}
	if u.Scheme == "http" && u.Hostname() != "localhost" && !net.ParseIP(u.Hostname()).IsLoopback() {
		return false
	}
	origin := u.Scheme + "://" + u.Host
	path, ok := strings.CutPrefix(raw, origin+"/")
	if !ok || !auth.ValidHTTPSOrigin("https://"+u.Host) || !strings.HasSuffix(path, "/") {
		return false
	}
	for part := range strings.SplitSeq(strings.TrimSuffix(path, "/"), "/") {
		decoded, err := url.PathUnescape(part)
		if err != nil || decoded == "" || decoded == "." || decoded == ".." || strings.ContainsAny(decoded, "/\\") ||
			!utf8.ValidString(decoded) || strings.IndexFunc(decoded, unicode.IsControl) >= 0 ||
			strings.ReplaceAll(url.QueryEscape(decoded), "+", "%20") != part {
			return false
		}
	}
	return true
}
