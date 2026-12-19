package executor

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShellExecutor_Execute(t *testing.T) {
	exec := NewShellExecutor()
	ctx := context.Background()

	t.Run("simple command stdout", func(t *testing.T) {
		result, err := exec.Execute(ctx, "echo hello", Options{Cwd: t.TempDir()})
		require.NoError(t, err)
		assert.Equal(t, 0, result.ExitCode)
		assert.Equal(t, "hello", result.Stdout)
		assert.False(t, result.TimedOut)
	})

	t.Run("captures stderr", func(t *testing.T) {
		result, err := exec.Execute(ctx, "echo error >&2", Options{Cwd: t.TempDir()})
		require.NoError(t, err)
		assert.Equal(t, 0, result.ExitCode)
		assert.Equal(t, "error", result.Stderr)
	})

	t.Run("nonzero exit code", func(t *testing.T) {
		result, err := exec.Execute(ctx, "exit 42", Options{Cwd: t.TempDir()})
		require.NoError(t, err)
		assert.Equal(t, 42, result.ExitCode)
	})

	t.Run("multiline output", func(t *testing.T) {
		result, err := exec.Execute(ctx, "echo 'line1\nline2'", Options{Cwd: t.TempDir()})
		require.NoError(t, err)
		assert.Contains(t, result.Stdout, "line1")
		assert.Contains(t, result.Stdout, "line2")
	})

	t.Run("respects cwd", func(t *testing.T) {
		dir := t.TempDir()
		result, err := exec.Execute(ctx, "pwd", Options{Cwd: dir})
		require.NoError(t, err)
		assert.Contains(t, result.Stdout, dir)
	})

	t.Run("passes environment variables", func(t *testing.T) {
		result, err := exec.Execute(ctx, "echo $TEST_VAR", Options{
			Cwd: t.TempDir(),
			Env: []string{"TEST_VAR=hello_world"},
		})
		require.NoError(t, err)
		assert.Equal(t, "hello_world", result.Stdout)
	})

	t.Run("timeout returns exit code 124", func(t *testing.T) {
		result, err := exec.Execute(ctx, "sleep 10", Options{
			Cwd:     t.TempDir(),
			Timeout: 100 * time.Millisecond,
		})
		require.NoError(t, err)
		assert.True(t, result.TimedOut)
		assert.Equal(t, 124, result.ExitCode)
	})
}

func TestExecuteArgsTreatsArgsLiterally(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "pwned")
	e := NewShellExecutor()

	// If args were passed through a shell, $(...) / ; would execute and create marker.
	res, err := e.ExecuteArgs(context.Background(), "echo", []string{"$(touch " + marker + ")", "; touch " + marker}, Options{Cwd: dir})
	require.NoError(t, err)
	assert.Equal(t, 0, res.ExitCode)
	_, statErr := os.Stat(marker)
	assert.True(t, os.IsNotExist(statErr), "args must be literal, not shell-evaluated")
	assert.Contains(t, res.Stdout, "$(touch") // echoed verbatim
}

func TestCommandThatCannotBeStarted(t *testing.T) {
	missing := Options{Cwd: filepath.Join(t.TempDir(), "missing")}

	_, err := NewShellExecutor().ExecuteArgs(context.Background(), "true", nil, missing)
	require.ErrorIs(t, err, ErrNotStarted)
	_, err = NewShellExecutor().Execute(context.Background(), "true", missing)
	require.ErrorIs(t, err, ErrNotStarted)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err := NewShellExecutor().ExecuteArgs(ctx, "true", nil, Options{})
	require.NoError(t, err, "a cancelled command fails like one that was killed")
	assert.Equal(t, 1, result.ExitCode)
}

func TestRawStdout(t *testing.T) {
	result, err := NewShellExecutor().ExecuteArgs(context.Background(), "printf", []string{" a \n"}, Options{RawStdout: true})
	require.NoError(t, err)
	assert.Equal(t, " a \n", result.Stdout)
}

func TestExecuteArgsCapturesExit(t *testing.T) {
	e := NewShellExecutor()
	res, err := e.ExecuteArgs(context.Background(), "false", nil, Options{Cwd: t.TempDir()})
	require.NoError(t, err)
	assert.Equal(t, 1, res.ExitCode)
}
