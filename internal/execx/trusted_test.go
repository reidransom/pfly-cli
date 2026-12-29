package execx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTrustedBinaryPinsExecutableOutsideProject(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	dir := filepath.Join(home, ".local/bin")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const name = "pfly-test-native"
	path := filepath.Join(dir, name)
	env := []string{"HOME=" + home, "PATH=" + root}
	var binary TrustedBinary
	resolve := func() (string, error) { return binary.Resolve(NewOSRunner(env), env, root, name) }
	write := func(path string, contents []byte) {
		t.Helper()
		if err := os.WriteFile(path, contents, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, name), []byte("#!/bin/sh\nexit 0\n"))
	if _, err := resolve(); err == nil {
		t.Fatal("accepted project PATH")
	}
	write(path, []byte("#!/bin/sh\nexit 0\n"))
	if _, err := resolve(); err == nil {
		t.Fatal("accepted script wrapper")
	}
	program, err := os.ReadFile("/usr/bin/true")
	if err != nil {
		t.Skip("native test executable unavailable")
	}
	write(path, program)
	if got, err := resolve(); err != nil || got != path {
		t.Fatalf("trusted binary not found: %v", err)
	}
	write(path+".replacement", program)
	if err := os.Rename(path+".replacement", path); err != nil {
		t.Fatal(err)
	}
	if _, err := resolve(); err == nil {
		t.Fatal("allowed executable substitution after prepare")
	}
}

func TestRunnerDoesNotInheritSessionSecrets(t *testing.T) {
	token := "host_" + strings.Repeat("a", 43)
	r := NewOSRunner([]string{"OTHER=" + token, "GIT_SECRET=gitat_secret", "PFLY_API_TOKEN=private", "PROVIDER_TOKEN=manual"})
	res, err := r.Run(t.Context(), Spec{Name: "/usr/bin/env"})
	if err != nil || res.Stdout != "PROVIDER_TOKEN=manual\n" {
		t.Fatal("ambient session secrets escaped or generic credentials lost")
	}
	res, err = r.Run(t.Context(), Spec{Name: "/usr/bin/env", Env: []string{}, ExtraEnv: []string{"PFLY_API_TOKEN=" + token}})
	if err != nil || res.Stdout != "PFLY_API_TOKEN="+token+"\n" {
		t.Fatal("private invocation inherited extra variables")
	}
}
