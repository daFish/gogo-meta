package cli

import (
	"os"
	"strings"
	"testing"
)

// TestMain keeps the tests out of the repository they run in: a git hook that
// runs them exports GIT_DIR and GIT_INDEX_FILE.
func TestMain(m *testing.M) {
	for _, variable := range os.Environ() {
		if name, _, _ := strings.Cut(variable, "="); strings.HasPrefix(name, "GIT_") {
			if err := os.Unsetenv(name); err != nil {
				panic(err)
			}
		}
	}
	os.Exit(m.Run())
}
