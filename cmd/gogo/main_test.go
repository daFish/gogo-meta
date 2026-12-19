package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const runGogo = "GOGO_TEST_RUN_MAIN"

// TestMain lets the test binary stand in for gogo, so that a signal can be sent
// to a process of its own.
func TestMain(m *testing.M) {
	if os.Getenv(runGogo) != "" {
		main()
		return
	}
	// A git hook that runs the tests exports GIT_DIR and GIT_INDEX_FILE, and the
	// tests would work on the repository of the hook.
	for _, variable := range os.Environ() {
		if name, _, _ := strings.Cut(variable, "="); strings.HasPrefix(name, "GIT_") {
			if err := os.Unsetenv(name); err != nil {
				panic(err)
			}
		}
	}
	os.Exit(m.Run())
}

func TestClosingTheTerminalDoesNotStrandLocalChanges(t *testing.T) {
	for name, value := range map[string]string{
		"GIT_CONFIG_GLOBAL":   os.DevNull,
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME":     "Test",
		"GIT_AUTHOR_EMAIL":    "test@example.com",
		"GIT_COMMITTER_NAME":  "Test",
		"GIT_COMMITTER_EMAIL": "test@example.com",
	} {
		t.Setenv(name, value)
	}
	root := t.TempDir()
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = filepath.Join(root, dir)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %s:\n%s", strings.Join(args, " "), out)
		return strings.TrimSpace(string(out))
	}
	write := func(name, content string, mode os.FileMode) {
		t.Helper()
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), mode))
	}

	write("origin/story.txt", "one\n", 0o644)
	git("origin", "init", "-q", "-b", "main")
	git("origin", "add", ".")
	git("origin", "commit", "-q", "-m", "one")
	write("meta/.gogo", fmt.Sprintf(`{"projects":{"api":%q}}`, filepath.Join(root, "origin")), 0o644)
	git("meta", "clone", "-q", filepath.Join(root, "origin"), "api")
	git("meta/api", "switch", "-q", "-c", "feature/x")
	git("origin", "commit", "-q", "--allow-empty", "-m", "two")
	write("meta/api/mine.txt", "mine\n", 0o644)
	// Holds gogo up while the changes are in the stash.
	reached := filepath.Join(root, "reached")
	write("meta/api/.git/hooks/post-checkout", fmt.Sprintf("#!/bin/sh\ntouch '%s'\nsleep 1\n", reached), 0o755)

	self, err := os.Executable()
	require.NoError(t, err)
	gogo := exec.Command(self, "sync")
	gogo.Dir = filepath.Join(root, "meta")
	gogo.Env = append(os.Environ(), runGogo+"=1")
	var out bytes.Buffer
	gogo.Stdout, gogo.Stderr = &out, &out
	require.NoError(t, gogo.Start())
	require.Eventually(t, func() bool { _, err := os.Stat(reached); return err == nil }, 30*time.Second, 10*time.Millisecond)
	require.NoError(t, gogo.Process.Signal(syscall.SIGHUP))
	_ = gogo.Wait()

	assert.Equal(t, "feature/x", git("meta/api", "branch", "--show-current"), out.String())
	assert.Equal(t, "?? mine.txt", git("meta/api", "status", "--porcelain"))
	assert.Empty(t, git("meta/api", "stash", "list"))
}
