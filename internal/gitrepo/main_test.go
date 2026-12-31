package gitrepo

import (
	"os"
	"strings"
	"testing"
)

// Git hooks and `git rebase --exec` set GIT_DIR, which would send the test commits into the developer's repository.
func TestMain(m *testing.M) {
	for _, variable := range os.Environ() {
		if name, _, _ := strings.Cut(variable, "="); strings.HasPrefix(name, "GIT_") {
			_ = os.Unsetenv(name)
		}
	}
	os.Exit(m.Run())
}
