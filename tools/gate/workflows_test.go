package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What it costs when this fails: test.yml's scope job reads what a pull request changes with git
// diff, which by default lists a renamed file by its new name alone. A code file renamed into
// .changes/ would then read as a changelog-only change, and no test or checks job would run on it
// while verdict passed it.
func TestTheScopeJobSeesBothNamesOfARename(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "test.yml"))
	if err != nil {
		t.Fatal(err)
	}
	n, diffs := 0, 0
	for line := range strings.Lines(string(b)) {
		n++
		if !strings.Contains(line, "git diff") {
			continue
		}
		diffs++
		if !strings.Contains(line, "--no-renames") {
			t.Errorf("test.yml:%d: %s: a git diff without --no-renames lists a rename by its new name alone", n, strings.TrimSpace(line))
		}
	}
	if diffs == 0 {
		t.Error("test.yml runs no git diff: the scope job's check moved, and this test reads nothing")
	}
}
