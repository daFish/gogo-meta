package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/daFish/gogo-meta/internal/config"
	"github.com/daFish/gogo-meta/internal/executor"
	"github.com/daFish/gogo-meta/internal/giturl"
	"github.com/daFish/gogo-meta/internal/output"
	"github.com/spf13/cobra"
)

func newProjectCreateCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "create <folder> <url>",
		Short: "Create a new project",
		Long:  "Create a new project.\n\n" + projectTargetHelp,
		Args:  cobra.ExactArgs(2),
		RunE:  runProjectCreate,
	}
	addProjectTargetFlags(cmd)
	return cmd
}

func runProjectCreate(cmd *cobra.Command, args []string) error {
	folder := args[0]
	url := args[1]

	if !config.IsSafeProjectPath(folder) {
		return fmt.Errorf("invalid project folder %q: must be relative and stay within the repository", folder)
	}

	if err := giturl.Validate(url); err != nil {
		return err
	}

	metaDir, err := requireMetaDir()
	if err != nil {
		return err
	}

	projectDir := filepath.Join(metaDir, folder)
	if _, err := os.Stat(projectDir); err == nil {
		return fmt.Errorf("directory %q already exists", folder)
	}

	target, err := resolveProjectTarget(cmd, metaDir)
	if err != nil {
		return err
	}
	projectPath, err := target.prepare(folder, url)
	if err != nil {
		return err
	}

	output.Info(fmt.Sprintf("Creating new project: %s", folder))

	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		return err
	}

	exec := executor.NewShellExecutor()
	ctx := cmd.Context()

	initResult, err := exec.ExecuteArgs(ctx, "git", []string{"init"}, executor.Options{Cwd: projectDir})
	if err != nil {
		return err
	}
	if initResult.ExitCode != 0 {
		return fmt.Errorf("failed to initialize git repository: %s", initResult.Stderr)
	}

	remoteResult, err := exec.ExecuteArgs(ctx, "git", []string{"remote", "add", "origin", url}, executor.Options{Cwd: projectDir})
	if err != nil {
		return err
	}
	if remoteResult.ExitCode != 0 {
		return fmt.Errorf("failed to add remote: %s", remoteResult.Stderr)
	}

	if err := target.register(projectPath, url); err != nil {
		return err
	}

	if target.isLocal() {
		if err := target.ignore(projectPath); err != nil {
			return err
		}
	} else {
		appendToExistingGitignore(metaDir, folder)
	}

	output.Success(fmt.Sprintf("Created project %q", folder))
	output.Info(fmt.Sprintf("Repository initialized with remote: %s", url))
	return nil
}

func appendToExistingGitignore(metaDir, folder string) {
	gitignorePath := filepath.Join(metaDir, ".gitignore")
	if _, err := os.Stat(gitignorePath); err == nil {
		f, err := os.OpenFile(gitignorePath, os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = f.WriteString("\n" + folder + "\n")
			_ = f.Close()
			output.Info(fmt.Sprintf("Added %s to .gitignore", folder))
		}
	}
}
