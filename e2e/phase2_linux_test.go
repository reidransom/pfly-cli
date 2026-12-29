//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestPhase2TerminalConsent(t *testing.T) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("pseudo-terminals unavailable: %v", err)
	}
	defer master.Close()
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	id, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	tty, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", id), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer tty.Close()

	w := newWebsite(t)
	dir := w.open()
	w.write(dir, "index.md", "# Ready\n")
	w.git(dir, "commit", "-am", "Review this")
	rev := w.git(dir, "rev-parse", "HEAD")
	review := "Ready to publish your website.\n\nWorking version: preview\nRevision: " + rev + "\nSubject: \"Review this\"\n" +
		"Changed files:\nM\tindex.md\nWebsite remote: origin\n" +
		"Live Website: " + liveURL + "\n\nThese changes will become publicly visible.\n" +
		"Publish this revision to the Live Website? [y/N]\n"
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for _, answer := range []string{"\n", "yes\n"} {
		if _, err := master.WriteString(answer); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(ctx, pflyBinaryPath, "publish")
		cmd.Dir, cmd.Env, cmd.Stdin = dir, w.env, tty
		out, err := cmd.CombinedOutput()
		text := string(out)
		assertNoSecrets(t, "publish", text, "fixture-secret")
		if !strings.Contains(text, review) || strings.Contains(text, "Live base:") ||
			strings.Contains(text, w.base) {
			t.Fatalf("unexpected publication review: %s", text)
		}
		if answer == "\n" {
			if err == nil || !strings.Contains(text, "Publication cancelled.") {
				t.Fatal(text)
			}
			w.state(dir, w.base, "")
			w.log("attempts", "")
			w.log("releases", "")
		} else {
			if err != nil || !strings.Contains(text, "Your Live Website has been published.") {
				t.Fatal(text)
			}
			w.state(dir, w.base, rev)
			w.log("releases", liveURL+" "+rev+"\n")
		}
	}
}
