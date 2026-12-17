package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	gitExcludeManagedHeader = "# >>> gogo-meta managed (.gogo.local project directories) — do not edit"
	gitExcludeManagedFooter = "# <<< gogo-meta managed"
)

// SyncGitExcludeManagedBlock rewrites the gogo-meta-managed block in
// <metaDir>/.git/info/exclude so it lists exactly entries.
//
// ponytail: assumes .git is a directory (the normal umbrella-repo case). Worktrees
// and submodules use a `.git` *file*; resolve via `git rev-parse --git-path info/exclude`
// in the CLI layer if those must be supported.
func SyncGitExcludeManagedBlock(metaDir string, entries []string) (bool, error) {
	excludePath, ok := gitExcludePath(metaDir)
	if !ok {
		return false, nil
	}

	var original string
	if FileExists(excludePath) {
		b, rerr := os.ReadFile(excludePath)
		if rerr != nil {
			return false, rerr
		}
		original = string(b)
	}

	uniq := dedupeSorted(entries)

	if len(uniq) == 0 && !strings.Contains(original, gitExcludeManagedHeader) {
		return false, nil
	}

	kept, ok := stripManagedBlock(original)
	if !ok {
		return false, unclosedBlockError(excludePath)
	}

	result := assembleExclude(kept, uniq)
	if result == original {
		return false, nil
	}

	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return false, err
	}
	return true, os.WriteFile(excludePath, []byte(result), 0o644) // #nosec G306
}

// AddToGitExclude adds an entry to <metaDir>/.git/info/exclude, outside the
// managed block, so that SyncGitExcludeManagedBlock never prunes it. Returns
// true if the entry was added, false if it already existed outside the block or
// .git is not a directory.
func AddToGitExclude(metaDir, entry string) (bool, error) {
	excludePath, ok := gitExcludePath(metaDir)
	if !ok {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return false, err
	}
	if !FileExists(excludePath) {
		return appendUniqueLine(excludePath, entry)
	}

	content, err := os.ReadFile(excludePath)
	if err != nil {
		return false, err
	}
	kept, ok := stripManagedBlock(string(content))
	if !ok {
		return false, unclosedBlockError(excludePath)
	}
	for _, line := range kept {
		if strings.TrimSpace(line) == entry {
			return false, nil
		}
	}
	return true, appendLine(excludePath, content, entry)
}

func unclosedBlockError(excludePath string) error {
	return fmt.Errorf(
		"%s: gogo-meta managed block header found without its footer line (%q) — file left untouched, restore the footer or remove the block manually",
		excludePath, gitExcludeManagedFooter)
}

func gitExcludePath(metaDir string) (string, bool) {
	gitDir := filepath.Join(metaDir, ".git")
	if info, err := os.Stat(gitDir); err != nil || !info.IsDir() {
		return "", false
	}
	return filepath.Join(gitDir, "info", "exclude"), true
}

func stripManagedBlock(content string) (out []string, ok bool) {
	if content == "" {
		return nil, true
	}
	lines := strings.Split(content, "\n")
	out = make([]string, 0, len(lines))
	inBlock := false
	for _, ln := range lines {
		switch strings.TrimSpace(ln) {
		case gitExcludeManagedHeader:
			inBlock = true
			continue
		case gitExcludeManagedFooter:
			if inBlock {
				inBlock = false
				continue
			}
		}
		if !inBlock {
			out = append(out, ln)
		}
	}
	if inBlock {
		return nil, false
	}
	return out, true
}

func assembleExclude(kept, entries []string) string {
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}
	var b strings.Builder
	for _, ln := range kept {
		b.WriteString(ln)
		b.WriteString("\n")
	}
	if len(entries) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(gitExcludeManagedHeader + "\n")
		for _, e := range entries {
			b.WriteString(e + "\n")
		}
		b.WriteString(gitExcludeManagedFooter + "\n")
	}
	return b.String()
}

func dedupeSorted(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
