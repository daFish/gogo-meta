package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/daFish/gogo-meta/internal/config"
	"github.com/daFish/gogo-meta/internal/giturl"
	"github.com/daFish/gogo-meta/internal/output"
	"github.com/spf13/cobra"
)

const projectTargetHelp = `The project is registered in the primary config. Use --local to register it in
your personal .gogo.local file instead, or -f <file> to register it in another
overlay. The file is created when it does not exist yet. Only one target can be
given: -f cannot be repeated here or combined with --local.`

func addProjectTargetFlags(cmd *cobra.Command) {
	cmd.Flags().Bool("local", false, "Register the project in .gogo.local instead of the primary config")
}

type projectTargetKind int

const (
	targetPrimary projectTargetKind = iota
	// targetLocal is the .gogo.local file that is merged into the primary config.
	targetLocal
	// targetUnmergedLocal is a .gogo.local file that only takes effect when it is
	// passed with -f: its format differs from the primary config, or it sits in
	// another directory.
	targetUnmergedLocal
	targetOverlay
)

// projectTarget is the one config file a write command registers a project in.
type projectTarget struct {
	kind        projectTargetKind
	metaDir     string
	primaryPath string
	path        string
	name        string
}

// resolveProjectTarget picks the config file to write from --local and -f, and
// makes sure that it can be read and, when it is an overlay, written, so that a
// command fails before it changes anything.
func resolveProjectTarget(cmd *cobra.Command, metaDir string) (projectTarget, error) {
	primaryPath, err := config.FindMetaFileUp(metaDir)
	if err != nil {
		return projectTarget{}, err
	}

	local, err := cmd.Flags().GetBool("local")
	if err != nil {
		return projectTarget{}, err
	}
	files := config.GetOverlayFiles()
	fileFlagUsed := len(files) > 0 || cmd.Flags().Changed("file")

	target := projectTarget{metaDir: metaDir, primaryPath: primaryPath}
	switch {
	case local && fileFlagUsed:
		return projectTarget{}, errors.New("ambiguous write target: use either --local or -f, not both")
	case local:
		target.kind = targetLocal
		target.name = config.LocalFilenameForPrimary(filepath.Base(primaryPath))
		target.path = filepath.Join(metaDir, target.name)
	case fileFlagUsed:
		if len(files) != 1 {
			return projectTarget{}, fmt.Errorf("ambiguous write target: -f must name exactly one config file, got %d", len(files))
		}
		if err := target.useFile(files[0]); err != nil {
			return projectTarget{}, err
		}
	default:
		// A .gogo.yml primary is rewritten as .gogo.yaml, see issue #120.
		target.kind = targetPrimary
		target.name = config.FilenameForFormat(config.DetectFormat(primaryPath))
		target.path = filepath.Join(metaDir, target.name)
	}

	if _, err := target.read(); err != nil {
		return projectTarget{}, err
	}
	if target.kind != targetPrimary {
		if err := target.checkWritable(); err != nil {
			return projectTarget{}, fmt.Errorf("cannot write config file %s: %w", target.name, err)
		}
	}
	if target.kind == targetUnmergedLocal {
		output.Warning(fmt.Sprintf("%s is not merged automatically beside %s and only takes effect with -f; use --local to write %s",
			target.name, filepath.Base(primaryPath), config.LocalFilenameForPrimary(filepath.Base(primaryPath))))
	}
	return target, nil
}

func (t *projectTarget) useFile(file string) error {
	t.name = file
	t.path = file
	if !filepath.IsAbs(file) {
		t.path = filepath.Join(t.metaDir, file)
	}

	if _, err := os.Stat(filepath.Dir(t.path)); err != nil {
		return fmt.Errorf("cannot write config file %s: %w", file, err)
	}

	primaryName := filepath.Base(t.primaryPath)
	mergedLocal := filepath.Join(t.metaDir, config.LocalFilenameForPrimary(primaryName))
	switch {
	case isSameFile(t.path, t.primaryPath):
		t.kind = targetPrimary
	case isSameFile(t.path, mergedLocal):
		t.kind = targetLocal
	case t.isUnmergedLocalFile():
		t.kind = targetUnmergedLocal
	default:
		t.kind = targetOverlay
		return t.refuseReservedName()
	}
	return nil
}

func (t projectTarget) isUnmergedLocalFile() bool {
	if slices.Contains(config.LocalOverlayNames, filepath.Base(t.path)) {
		return true
	}
	return slices.ContainsFunc(config.LocalOverlayNames, func(name string) bool {
		return isSameFile(t.path, filepath.Join(t.metaDir, name))
	})
}

// refuseReservedName keeps gogo from creating a file that it would then find as
// the primary config. Names are compared without regard to case, because the
// file system may not tell .GOGO from .gogo.
func (t projectTarget) refuseReservedName() error {
	if config.FileExists(t.path) || !isSameFile(filepath.Dir(t.path), t.metaDir) {
		return nil
	}
	for _, reserved := range slices.Concat(config.MetaFileCandidates, config.LocalOverlayNames) {
		if strings.EqualFold(filepath.Base(t.path), reserved) {
			return fmt.Errorf("refusing to create %s: %s is a reserved config name, and the primary config is %s",
				t.name, reserved, filepath.Base(t.primaryPath))
		}
	}
	return nil
}

// isSameFile reports whether both paths lead to one file, also through symlinks
// or on a file system that ignores case. Equal paths need not exist.
func isSameFile(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// checkWritable opens the target for writing without changing it. A file that
// does not exist yet is created and removed again.
func (t projectTarget) checkWritable() error {
	if config.FileExists(t.path) {
		file, err := os.OpenFile(t.path, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		return file.Close()
	}
	if _, err := os.Lstat(t.path); err == nil {
		return errors.New("it is a symbolic link to a file that does not exist")
	}
	file, err := os.OpenFile(t.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Remove(t.path)
}

func (t projectTarget) isLocal() bool {
	return t.kind == targetLocal || t.kind == targetUnmergedLocal
}

// read returns the content of the target file alone, without anything that is
// merged into it or that it is merged into.
func (t projectTarget) read() (config.MetaConfig, error) {
	switch t.kind {
	case targetPrimary:
		result, err := config.ReadMetaConfig(t.metaDir, []string{})
		if err != nil {
			return config.MetaConfig{}, err
		}
		return result.Config, nil
	case targetLocal:
		cfg, err := config.ReadLocalOverlay(t.primaryPath)
		if err != nil {
			return config.MetaConfig{}, err
		}
		if cfg != nil {
			return *cfg, nil
		}
	default:
		if config.FileExists(t.path) {
			cfg, err := config.ReadOverlayConfig(t.path)
			if err != nil {
				return config.MetaConfig{}, err
			}
			return *cfg, nil
		}
	}
	return config.CreateDefaultConfig(), nil
}

// register adds the project to the target file. It reads the file again,
// because a clone may have taken long enough for it to have changed.
func (t projectTarget) register(projectPath, url string) error {
	cfg, err := t.read()
	if err != nil {
		return err
	}
	if err := config.WriteConfigFile(t.path, config.AddProject(cfg, projectPath, url)); err != nil {
		return err
	}
	if t.kind != targetPrimary {
		output.Info(fmt.Sprintf("Added %s to %s", projectPath, t.name))
	}
	return nil
}

// prepare returns the path to register the folder under. For an overlay that is
// the path under which another config already declares it, however the folder is
// spelled, because configs are merged by the exact path. prepare warns about
// every config merged before the target that declares another repository there.
func (t projectTarget) prepare(folder, url string) (string, error) {
	if t.kind == targetPrimary {
		return folder, nil
	}

	own, err := t.read()
	if err != nil {
		return "", err
	}
	primary, err := config.ReadMetaConfig(t.metaDir, []string{})
	if err != nil {
		return "", err
	}

	projectPath := filepath.Clean(folder)
	if declared, ok := config.LookupProject(own, folder); ok {
		projectPath = declared
	}
	if declared, ok := t.lookupEarlier(filepath.Base(t.primaryPath), primary.Config, folder, url); ok {
		projectPath = declared
	}
	if t.kind == targetLocal {
		return projectPath, nil
	}

	local, err := config.ReadLocalOverlay(t.primaryPath)
	if err != nil {
		return "", err
	}
	if local != nil {
		localName := config.LocalFilenameForPrimary(filepath.Base(t.primaryPath))
		if declared, ok := t.lookupEarlier(localName, *local, folder, url); ok {
			projectPath = declared
		}
	}
	return projectPath, nil
}

func (t projectTarget) lookupEarlier(name string, cfg config.MetaConfig, folder, url string) (string, bool) {
	declared, ok := config.LookupProject(cfg, folder)
	if !ok {
		return "", false
	}
	if giturl.Canonical(cfg.Projects[declared]) != giturl.Canonical(url) {
		output.Warning(fmt.Sprintf("%s declares %q with another URL, which the entry in %s overrides", name, declared, t.name))
		output.Info(fmt.Sprintf("%s: %s", name, giturl.Redact(cfg.Projects[declared])))
		output.Info(fmt.Sprintf("%s: %s", t.name, giturl.Redact(url)))
	}
	return declared, true
}

// ignore keeps the project directory out of the meta repository: through the
// shared .gitignore, or for a personal project through .git/info/exclude, which
// is never committed.
func (t projectTarget) ignore(projectPath string) error {
	if t.isLocal() {
		if err := ensureLocalConfigIgnored(t.metaDir); err != nil {
			return err
		}
		return t.exclude(projectPath)
	}

	added, addErr := config.AddToGitignore(t.metaDir, projectPath)
	if addErr != nil {
		output.Warning(fmt.Sprintf("%s is not ignored: %v", projectPath, addErr))
	}
	if err := ensureLocalConfigIgnored(t.metaDir); err != nil {
		return err
	}
	if added && addErr == nil {
		output.Info(fmt.Sprintf("Added %s to .gitignore", projectPath))
	}
	return nil
}

func (t projectTarget) exclude(projectPath string) error {
	excludable, err := t.isRootOfRegularClone()
	if err != nil {
		return err
	}
	if !excludable {
		output.Warning(fmt.Sprintf("%s is not ignored: gogo updates info/exclude only when the meta directory is the root of a regular clone, not in a worktree, submodule or subdirectory", projectPath))
		return nil
	}

	// The managed block mirrors the merged .gogo.local file, and every sync
	// prunes what is not in there.
	if t.kind == targetUnmergedLocal {
		added, err := config.AddToGitExclude(t.metaDir, filepath.Clean(projectPath))
		if err != nil {
			return fmt.Errorf("adding %s to .git/info/exclude: %w", projectPath, err)
		}
		if added {
			output.Info(fmt.Sprintf("Added %s to .git/info/exclude", projectPath))
		}
		return nil
	}

	cfg, err := t.read()
	if err != nil {
		return err
	}
	return syncLocalExcludes(t.metaDir, cfg.Projects)
}

// isRootOfRegularClone reports whether .git/info/exclude of the meta directory
// is the file git reads. Outside of any repository there is nothing to ignore,
// which counts as fine.
func (t projectTarget) isRootOfRegularClone() (bool, error) {
	gitPath, err := config.FindFileUp(".git", t.metaDir)
	if err != nil || gitPath == "" {
		return err == nil, err
	}
	info, err := os.Stat(gitPath)
	if err != nil {
		return false, err
	}
	return info.IsDir() && filepath.Dir(gitPath) == filepath.Clean(t.metaDir), nil
}

func (t projectTarget) cloneLaterHint() string {
	if t.kind == targetPrimary || t.kind == targetLocal {
		return cloneLaterHint
	}
	return cloneLaterOverlayHint
}
