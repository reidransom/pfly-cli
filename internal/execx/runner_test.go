package execx

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCaptureLimitDoesNotLimitStreaming(t *testing.T) {
	var out, diag bytes.Buffer
	res, err := NewOSRunner(nil).Run(t.Context(), Spec{
		Name: "sh", Args: []string{"-c", "printf 12345; printf abcdef >&2"},
		CaptureLimit: 4, StdoutWriter: &out, StderrWriter: &diag,
	})
	if err != nil || res.Stdout != "1234" || !res.StdoutTruncated || res.Stderr != "abcd" || !res.StderrTruncated {
		t.Fatalf("captured %+v, %v", res, err)
	}
	if out.String() != "12345" || diag.String() != "abcdef" {
		t.Fatalf("streamed %q, %q", out.String(), diag.String())
	}
}

type cancelOnWrite struct{ cancel context.CancelFunc }

func (w cancelOnWrite) Write(p []byte) (int, error) {
	w.cancel()
	return len(p), nil
}

func TestCancellationStopsSubprocessesAndSuccessfulPreviewSurvives(t *testing.T) {
	dir := t.TempDir()
	runner := NewOSRunner(nil)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	// The child signals readiness, keeps the pipes open, then tries a write.
	res, err := runner.Run(ctx, Spec{
		Name: "sh", Dir: dir,
		Args:         []string{"-c", "(echo ready >&2; sleep 0.3; touch leaked) & wait"},
		StderrWriter: cancelOnWrite{cancel},
	})
	if err == nil || res.Stderr != "ready\n" || ctx.Err() != context.Canceled {
		t.Fatalf("expected cancellation, got %+v, %v", res, err)
	}
	previewCtx, stop := context.WithCancel(t.Context())
	_, err = runner.Run(previewCtx, Spec{
		Name: "sh", Dir: dir,
		Args: []string{"-c", "(sleep 0.5; touch preview) </dev/null >/dev/null 2>&1 &"},
	})
	stop()
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "preview")); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("preview process did not survive successful launcher exit")
		}
	}
	if _, err = os.Stat(filepath.Join(dir, "leaked")); !os.IsNotExist(err) {
		t.Fatalf("canceled child continued writing, stat error %v", err)
	}
}
