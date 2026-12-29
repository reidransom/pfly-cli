package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPendingPublish(t *testing.T) {
	for _, change := range []string{"none", "destination", "branch", "head", "remote", "expired", "summary"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			f, a, w := reviewFixture(t)
			report := newDeploymentReport()
			if _, err := a.reviewPublish(t.Context(), w, &report, false, defaultPublishMessage); err == nil || report.Plan == nil {
				t.Fatalf("expected a pending review, got %v", err)
			}
			path := filepath.Join(f.dir, ".git", "pfly", "pending-publish.json")
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatalf("expected private pending review, got %v, %v", info, err)
			}
			switch change {
			case "destination":
				f.write(f.log+".status", strings.Replace(reviewStatus, "LIVE", "elsewhere", 1))
			case "branch":
				f.git("switch", "-c", "another")
			case "head":
				f.git("commit", "--allow-empty", "-m", "changed")
			case "remote":
				f.git("remote", "set-url", "origin", filepath.Join(t.TempDir(), "elsewhere"))
			case "expired", "summary":
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var pending pendingPublish
				if err := json.Unmarshal(data, &pending); err != nil {
					t.Fatal(err)
				}
				if change == "expired" {
					pending.ExpiresAt = time.Now().Add(-time.Minute)
				} else {
					pending.Plan.Summary = "different"
				}
				data, err = json.Marshal(pending)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			_, err = a.reviewPublish(t.Context(), w, &deploymentReport{}, true, "")
			if change == "none" && err != nil || change != "none" && (err == nil || translateError(err, "", "").Code != "approval_stale") {
				t.Fatalf("unexpected confirmation result: %v", err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("pending review should have been consumed: %v", err)
			}
			if _, err := a.reviewPublish(t.Context(), w, &deploymentReport{}, true, ""); err == nil || translateError(err, "", "").Code != "approval_stale" {
				t.Fatalf("repeated confirmation should fail: %v", err)
			}
		})
	}
}

func TestPendingPublishLinkedWorktree(t *testing.T) {
	t.Parallel()
	f, a, w := reviewFixture(t)
	report := newDeploymentReport()
	if _, err := a.reviewPublish(t.Context(), w, &report, false, defaultPublishMessage); err == nil || report.Plan == nil {
		t.Fatalf("expected a pending review, got %v", err)
	}
	linked := filepath.Join(t.TempDir(), "linked")
	f.git("worktree", "add", "-b", "other", linked)
	// The original writer lock covers both worktrees.
	other := *w
	other.root = linked
	if _, err := other.takePendingPublish(t.Context()); err == nil || translateError(err, "", "").Code != "approval_stale" {
		t.Fatalf("linked worktree should start without a pending review: %v", err)
	}
	if err := other.savePendingPublish(t.Context(), report.Plan); err != nil {
		t.Fatal(err)
	}
	if _, err := other.takePendingPublish(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.takePendingPublish(t.Context()); err != nil {
		t.Fatalf("original worktree should retain its review: %v", err)
	}
}
