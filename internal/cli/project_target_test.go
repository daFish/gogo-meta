package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/daFish/gogo-meta/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const projectURL = "git@example.com:me/tool.git"

type projectTargetRepo struct {
	dir     string
	primary string
	local   string
}

// projectTargetRepos has a meta repository for every primary config filename.
var projectTargetRepos = []projectTargetRepo{
	{primary: ".gogo", local: ".gogo.local"},
	{primary: ".gogo.yaml", local: ".gogo.local.yaml"},
	{primary: ".gogo.yml", local: ".gogo.local.yml"},
}

func forEachPrimary(t *testing.T, test func(t *testing.T, repo projectTargetRepo)) {
	t.Helper()
	for _, repo := range projectTargetRepos {
		t.Run(repo.primary, func(t *testing.T) {
			repo.dir = t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(repo.dir, ".git", "info"), 0o755))
			// Valid in both formats, and formatted unlike anything gogo writes.
			repo.write(t, repo.primary, `{ "projects": {"shared": "git@example.com:org/shared.git"} }`)
			initTestChdir(t, repo.dir)
			t.Cleanup(func() { config.SetOverlayFiles(nil) })
			test(t, repo)
		})
	}
}

func (r projectTargetRepo) write(t *testing.T, name, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(r.dir, name), []byte(content), 0o644))
}

func (r projectTargetRepo) read(t *testing.T, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(r.dir, name))
	if os.IsNotExist(err) {
		return ""
	}
	require.NoError(t, err)
	return string(content)
}

func (r projectTargetRepo) projects(t *testing.T, name string) map[string]string {
	t.Helper()
	cfg, err := config.ReadOverlayConfig(filepath.Join(r.dir, name))
	require.NoError(t, err)
	return cfg.Projects
}

func (r projectTargetRepo) entries(t *testing.T) []string {
	t.Helper()
	dirEntries, err := os.ReadDir(r.dir)
	require.NoError(t, err)
	names := make([]string, 0, len(dirEntries))
	for _, entry := range dirEntries {
		names = append(names, entry.Name())
	}
	return names
}

func runProjectCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	out := captureOutput(t)
	root := NewRootCommand("test")
	root.SetArgs(append([]string{"project"}, args...))
	err := root.Execute()
	return out.String(), err
}

func initRepoWithOrigin(t *testing.T, dir, url string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", url}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
}

func TestProjectCommandsWriteOnlyToTheLocalOverlay(t *testing.T) {
	source := filepath.Join(t.TempDir(), "source")
	initRepoWithOrigin(t, source, projectURL)

	tests := []struct {
		name  string
		setup func(t *testing.T, dir string)
		args  []string
		url   string
	}{
		{name: "import without clone", args: []string{"import", "tools/mine", projectURL, "--no-clone"}, url: projectURL},
		{name: "import with clone", args: []string{"import", "tools/mine", "file://" + source}, url: "file://" + source},
		{
			name:  "import an existing directory",
			setup: func(t *testing.T, dir string) { initRepoWithOrigin(t, filepath.Join(dir, "tools", "mine"), projectURL) },
			args:  []string{"import", "tools/mine"},
			url:   projectURL,
		},
		{name: "create", args: []string{"create", "tools/mine", projectURL}, url: projectURL},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, existing := range []bool{false, true} {
				name := "new file"
				if existing {
					name = "existing file"
				}
				t.Run(name, func(t *testing.T) {
					forEachPrimary(t, func(t *testing.T, repo projectTargetRepo) {
						want := map[string]string{"tools/mine": tt.url}
						if existing {
							repo.write(t, repo.local, `{"projects": {"other": "git@example.com:me/other.git"}}`)
							want["other"] = "git@example.com:me/other.git"
						}
						if tt.setup != nil {
							tt.setup(t, repo.dir)
						}
						primary := repo.read(t, repo.primary)

						out, err := runProjectCommand(t, append(tt.args, "--local")...)
						require.NoError(t, err)

						assert.Equal(t, want, repo.projects(t, repo.local))
						assert.Equal(t, primary, repo.read(t, repo.primary))
						assert.Contains(t, out, "Added tools/mine to "+repo.local)

						assert.NotContains(t, repo.read(t, ".gitignore"), "tools/mine")
						assert.Contains(t, repo.read(t, ".gitignore"), repo.local+"\n")
						for project := range want {
							assert.Contains(t, readExcludeFile(t, repo.dir), project+"\n")
						}
						assert.NotContains(t, readExcludeFile(t, repo.dir), "shared")
					})
				})
			}
		})
	}
}

func TestProjectCommandsWriteOnlyToTheNamedOverlay(t *testing.T) {
	for _, command := range [][]string{
		{"import", "svc", projectURL, "--no-clone"},
		{"create", "svc", projectURL},
	} {
		t.Run(command[0], func(t *testing.T) {
			for _, tt := range []struct {
				name     string
				overlay  string
				existing bool
			}{
				{"new JSON file", ".gogo.devops", false},
				{"existing JSON file", ".gogo.devops", true},
				{"new YAML file", "devops.yaml", false},
				{"existing YAML file", "devops.yaml", true},
			} {
				t.Run(tt.name, func(t *testing.T) {
					forEachPrimary(t, func(t *testing.T, repo projectTargetRepo) {
						overlay := tt.overlay
						want := map[string]string{"svc": projectURL}
						if tt.existing {
							repo.write(t, overlay, `{"projects": {"ops": "git@example.com:org/ops.git"}}`)
							want["ops"] = "git@example.com:org/ops.git"
						}
						repo.write(t, ".gitignore", "node_modules\n")
						repo.write(t, repo.local, `{"projects": {"personal": "git@example.com:me/personal.git"}}`)
						primary, local := repo.read(t, repo.primary), repo.read(t, repo.local)

						_, err := runProjectCommand(t, append(command, "-f", overlay)...)
						require.NoError(t, err)

						assert.Equal(t, want, repo.projects(t, overlay))
						assert.Equal(t, config.DetectFormat(overlay) == config.FormatJSON,
							strings.HasPrefix(repo.read(t, overlay), "{"), "the file extension decides the format")
						assert.Equal(t, primary, repo.read(t, repo.primary))
						assert.Equal(t, local, repo.read(t, repo.local))
						assert.Contains(t, repo.read(t, ".gitignore"), "svc\n")
						assert.NotContains(t, repo.read(t, ".git/info/exclude"), "svc")
					})
				})
			}
		})
	}
}

func TestProjectOverlayIsRelativeToThePrimaryConfig(t *testing.T) {
	forEachPrimary(t, func(t *testing.T, repo projectTargetRepo) {
		subdir := filepath.Join(repo.dir, "sub")
		require.NoError(t, os.MkdirAll(subdir, 0o755))
		initTestChdir(t, subdir)

		_, err := runProjectCommand(t, "import", "svc", projectURL, "--no-clone", "-f", ".gogo.devops")
		require.NoError(t, err)

		assert.Contains(t, repo.projects(t, ".gogo.devops"), "svc")
		assert.NoFileExists(t, filepath.Join(subdir, ".gogo.devops"))
	})
}

func TestProjectOverlayKeepsTheOtherKeys(t *testing.T) {
	forEachPrimary(t, func(t *testing.T, repo projectTargetRepo) {
		repo.write(t, repo.local, `{
			"projects": {}, "ignore": ["dist"], "groups": {"mine": ["shared"]},
			"commands": {"build": "make"}, "execution": {"mode": "sequential"}
		}`)
		before, err := config.ReadOverlayConfig(filepath.Join(repo.dir, repo.local))
		require.NoError(t, err)

		_, err = runProjectCommand(t, "import", "svc", projectURL, "--no-clone", "--local")
		require.NoError(t, err)

		after, err := config.ReadOverlayConfig(filepath.Join(repo.dir, repo.local))
		require.NoError(t, err)
		assert.Equal(t, config.AddProject(*before, "svc", projectURL), *after)
	})
}

func TestProjectFileFlagNamingTheLocalOverlay(t *testing.T) {
	forEachPrimary(t, func(t *testing.T, repo projectTargetRepo) {
		for i, file := range []string{repo.local, "./" + repo.local, filepath.Join(repo.dir, repo.local)} {
			folder := []string{"one", "two", "three"}[i]
			_, err := runProjectCommand(t, "import", folder, projectURL, "--no-clone", "-f", file)
			require.NoError(t, err)

			assert.Contains(t, repo.projects(t, repo.local), folder)
			assert.Contains(t, readExcludeFile(t, repo.dir), folder+"\n")
			assert.NotContains(t, repo.read(t, ".gitignore"), folder)
		}
	})
}

func TestProjectFileFlagNamingThePrimaryConfig(t *testing.T) {
	forEachPrimary(t, func(t *testing.T, repo projectTargetRepo) {
		_, err := runProjectCommand(t, "import", "svc", projectURL, "--no-clone", "-f", repo.primary)
		require.NoError(t, err)

		assert.Contains(t, repo.projects(t, repo.primary), "svc")
		assert.Contains(t, repo.projects(t, repo.primary), "shared")
		assert.Contains(t, repo.read(t, ".gitignore"), "svc\n")
	})
}

func TestProjectLocalOverlayInTheOtherFormat(t *testing.T) {
	forEachPrimary(t, func(t *testing.T, repo projectTargetRepo) {
		unmerged := ".gogo.local"
		if repo.primary == ".gogo" {
			unmerged = ".gogo.local.yaml"
		}
		repo.write(t, repo.local, `{"projects": {"personal": "git@example.com:me/personal.git"}}`)

		out, err := runProjectCommand(t, "import", "svc", projectURL, "--no-clone", "-f", unmerged)
		require.NoError(t, err)

		assert.Contains(t, out, "not merged automatically")
		assert.Contains(t, out, `Run "gogo update" with the same -f`)
		assert.Contains(t, repo.projects(t, unmerged), "svc")
		assert.NotContains(t, repo.read(t, ".gitignore"), "svc")

		require.NoError(t, syncLocalExcludes(repo.dir, repo.projects(t, repo.local)))
		assert.Contains(t, readExcludeFile(t, repo.dir), "svc\n", "syncing the merged overlay must not prune the entry")
		assert.Contains(t, readExcludeFile(t, repo.dir), "personal\n")
	})
}

func TestProjectCommandsFailBeforeChangingAnything(t *testing.T) {
	tests := []struct {
		name  string
		flags []string
		want  string
	}{
		{"several files", []string{"-f", "a.json", "-f", "b.json"}, "ambiguous write target"},
		{"comma-separated files", []string{"-f", "a.json,b.json"}, "ambiguous write target"},
		{"empty file", []string{"-f", ""}, "ambiguous write target"},
		{"local and file", []string{"--local", "-f", ".gogo.local"}, "ambiguous write target"},
		{"missing directory", []string{"-f", "missing/devops.json"}, "cannot write config file missing/devops.json"},
		{"invalid overlay", []string{"-f", "broken.json"}, "broken.json"},
	}
	for _, tt := range tests {
		for _, command := range [][]string{
			{"import", "svc", projectURL},
			{"import", "svc", projectURL, "--no-clone"},
			{"create", "svc", projectURL},
		} {
			t.Run(tt.name+"/"+command[0], func(t *testing.T) {
				forEachPrimary(t, func(t *testing.T, repo projectTargetRepo) {
					repo.write(t, "broken.json", `{"project": {}}`)
					entries, primary := repo.entries(t), repo.read(t, repo.primary)

					_, err := runProjectCommand(t, append(command, tt.flags...)...)
					require.ErrorContains(t, err, tt.want)

					assert.Equal(t, entries, repo.entries(t))
					assert.Equal(t, primary, repo.read(t, repo.primary))
				})
			})
		}
	}
}

func TestProjectOverlayNeverReplacesThePrimaryConfig(t *testing.T) {
	forEachPrimary(t, func(t *testing.T, repo projectTargetRepo) {
		others := []string{".gogo", ".GOGO"}
		if repo.primary == ".gogo" {
			others = []string{".gogo.yaml", ".Gogo.yaml"}
		}
		for _, other := range others {
			_, err := runProjectCommand(t, "import", "svc", projectURL, "--no-clone", "-f", other)
			require.ErrorContains(t, err, "refusing to create "+other)
			assert.NoFileExists(t, filepath.Join(repo.dir, other))
		}
	})
}

func TestProjectOverlayWarnsWhenItOverridesAnotherURL(t *testing.T) {
	const fork = "git@example.com:me/fork.git"
	tests := []struct {
		name   string
		folder string
		url    string
		flags  []string
		want   string
	}{
		{"primary by local", "shared", fork, []string{"--local"}, `declares "shared" with another URL`},
		{"primary by file", "shared", fork, []string{"-f", "x.json"}, `declares "shared" with another URL`},
		{"local by file", "personal", fork, []string{"-f", "x.json"}, `declares "personal" with another URL`},
		{"another spelling of the path", "./shared", fork, []string{"--local"}, `declares "shared" with another URL`},
		{"another spelling of the URL", "shared", "https://example.com/org/shared", []string{"--local"}, ""},
		{"own entry", "personal", fork, []string{"--local"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			forEachPrimary(t, func(t *testing.T, repo projectTargetRepo) {
				repo.write(t, repo.local, `{"projects": {"personal": "git@example.com:me/personal.git"}}`)

				out, err := runProjectCommand(t, append([]string{"import", tt.folder, tt.url, "--no-clone"}, tt.flags...)...)
				require.NoError(t, err)

				config.SetOverlayFiles(nil)
				if tt.flags[0] == "-f" {
					config.SetOverlayFiles(tt.flags[1:])
				}
				merged, err := readConfig()
				require.NoError(t, err)
				assert.Len(t, merged.Config.Projects, 2, "the directory must have exactly one entry")
				assert.Equal(t, tt.url, merged.Config.Projects[filepath.Clean(tt.folder)])

				if tt.want == "" {
					assert.NotContains(t, out, "another URL")
				} else {
					assert.Contains(t, out, tt.want)
				}
			})
		})
	}
}

func TestEveryProjectCommandWarnsAboutAnOverride(t *testing.T) {
	const fork = "git@example.com:me/fork.git"
	t.Run("create", func(t *testing.T) {
		forEachPrimary(t, func(t *testing.T, _ projectTargetRepo) {
			out, err := runProjectCommand(t, "create", "shared", fork, "--local")
			require.NoError(t, err)
			assert.Contains(t, out, `declares "shared" with another URL`)
		})
	})
	t.Run("import an existing directory", func(t *testing.T) {
		forEachPrimary(t, func(t *testing.T, repo projectTargetRepo) {
			initRepoWithOrigin(t, filepath.Join(repo.dir, "shared"), fork)
			out, err := runProjectCommand(t, "import", "shared", "--local")
			require.NoError(t, err)
			assert.Contains(t, out, `declares "shared" with another URL`)
		})
	})
}

func TestProjectLocalWarnsWhenItCannotExclude(t *testing.T) {
	forEachPrimary(t, func(t *testing.T, repo projectTargetRepo) {
		require.NoError(t, os.RemoveAll(filepath.Join(repo.dir, ".git")))

		out, err := runProjectCommand(t, "import", "norepo", projectURL, "--no-clone", "--local")
		require.NoError(t, err)
		assert.NotContains(t, out, "is not ignored", "outside of a git repository there is nothing to ignore")

		repo.write(t, ".git", "gitdir: /elsewhere\n")
		out, err = runProjectCommand(t, "import", "worktree", projectURL, "--no-clone", "--local")
		require.NoError(t, err)
		assert.Contains(t, out, "worktree is not ignored")
	})

	t.Run("subdirectory of a repository", func(t *testing.T) {
		parent := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(parent, ".git"), 0o755))
		repo := projectTargetRepo{dir: filepath.Join(parent, "meta")}
		require.NoError(t, os.Mkdir(repo.dir, 0o755))
		repo.write(t, ".gogo", `{"projects": {}}`)
		initTestChdir(t, repo.dir)

		out, err := runProjectCommand(t, "import", "svc", projectURL, "--no-clone", "--local")
		require.NoError(t, err)
		assert.Contains(t, out, "svc is not ignored")
	})
}

func TestProjectLocalExcludesACleanPath(t *testing.T) {
	forEachPrimary(t, func(t *testing.T, repo projectTargetRepo) {
		_, err := runProjectCommand(t, "import", "./tools/mine/", projectURL, "--no-clone", "--local")
		require.NoError(t, err)

		assert.Equal(t, map[string]string{"tools/mine": projectURL}, repo.projects(t, repo.local))
		assert.Contains(t, readExcludeFile(t, repo.dir), "\ntools/mine\n")
	})
}

func TestProjectFileFlagFollowsLinksToTheLocalOverlay(t *testing.T) {
	forEachPrimary(t, func(t *testing.T, repo projectTargetRepo) {
		repo.write(t, "dotfile.json", `{"projects": {}}`)
		repo.write(t, "dotfile.yaml", `{"projects": {}}`)
		target := "dotfile.json"
		if config.DetectFormat(repo.local) == config.FormatYAML {
			target = "dotfile.yaml"
		}
		require.NoError(t, os.Symlink(target, filepath.Join(repo.dir, repo.local)))

		_, err := runProjectCommand(t, "import", "svc", projectURL, "--no-clone", "-f", target)
		require.NoError(t, err)

		assert.Contains(t, repo.projects(t, repo.local), "svc")
		assert.Contains(t, readExcludeFile(t, repo.dir), "svc\n")
		assert.NotContains(t, repo.read(t, ".gitignore"), "svc")
	})
}

func TestProjectLocalOverlayInAnotherDirectory(t *testing.T) {
	forEachPrimary(t, func(t *testing.T, repo projectTargetRepo) {
		require.NoError(t, os.Mkdir(filepath.Join(repo.dir, "sub"), 0o755))

		out, err := runProjectCommand(t, "import", "svc", projectURL, "--no-clone", "-f", "sub/"+repo.local)
		require.NoError(t, err)

		assert.Contains(t, out, "not merged automatically")
		assert.Contains(t, readExcludeFile(t, repo.dir), "svc\n")
		assert.NotContains(t, repo.read(t, ".gitignore"), "svc")
	})
}

func TestProjectCommandsCheckThatTheTargetIsWritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write to every file")
	}
	forEachPrimary(t, func(t *testing.T, repo projectTargetRepo) {
		repo.write(t, "readonly.json", `{"projects": {}}`)
		require.NoError(t, os.Chmod(filepath.Join(repo.dir, "readonly.json"), 0o444))
		require.NoError(t, os.Symlink("missing", filepath.Join(repo.dir, repo.local)))

		for _, flags := range [][]string{{"-f", "readonly.json"}, {"--local"}} {
			_, err := runProjectCommand(t, append([]string{"create", "svc", projectURL}, flags...)...)
			require.ErrorContains(t, err, "cannot write config file")
			assert.NoDirExists(t, filepath.Join(repo.dir, "svc"))
		}
	})
}

func TestProjectImportSucceedsWithAReadOnlyGitignore(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write to every file")
	}
	forEachPrimary(t, func(t *testing.T, repo projectTargetRepo) {
		repo.write(t, ".gitignore", strings.Join(config.LocalOverlayNames, "\n")+"\n")
		require.NoError(t, os.Chmod(filepath.Join(repo.dir, ".gitignore"), 0o444))

		out, err := runProjectCommand(t, "import", "svc", projectURL, "--no-clone")
		require.NoError(t, err)
		assert.Contains(t, out, "svc is not ignored")
	})
}

func TestProjectCommandsWriteToThePrimaryConfigByDefault(t *testing.T) {
	for _, command := range [][]string{
		{"import", "svc", projectURL, "--no-clone"},
		{"create", "svc", projectURL},
	} {
		t.Run(command[0], func(t *testing.T) {
			for _, repo := range projectTargetRepos {
				t.Run(repo.primary, func(t *testing.T) {
					written := repo.primary
					if repo.primary == ".gogo.yml" {
						written = ".gogo.yaml" // issue #120
					}
					repo.dir = t.TempDir()
					repo.write(t, repo.primary, `{"projects": {}}`)
					repo.write(t, repo.local, `{"projects": {"personal": "git@example.com:me/personal.git"}}`)
					repo.write(t, ".gitignore", "node_modules\n")
					local := repo.read(t, repo.local)
					initTestChdir(t, repo.dir)

					out, err := runProjectCommand(t, command...)
					require.NoError(t, err)

					assert.Equal(t, map[string]string{"svc": projectURL}, repo.projects(t, written))
					assert.Equal(t, local, repo.read(t, repo.local))
					assert.Contains(t, repo.read(t, ".gitignore"), "svc\n")
					assert.NotContains(t, out, "Added svc to .gogo")
				})
			}
		})
	}
}
