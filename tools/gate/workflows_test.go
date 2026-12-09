package main

import (
	"os"
	"path/filepath"
	"regexp"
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

// TestTheScopeJobSkipsOnlyAChangelogChange holds test.yml's scope job to its exact diff step, its
// one output, the diff step's code, and its one code=false, the changelog filter's.
//
// What it costs when this fails: a pull request that changes code lands on a run with no test and
// no checks, because a wider filter, an output mapped to a constant or a second code=false called
// it a changelog change, and verdict passes it.
func TestTheScopeJobSkipsOnlyAChangelogChange(t *testing.T) {
	t.Parallel()
	const step = `      - id: diff
        timeout-minutes: 2
        shell: bash
        env:
          EVENT: ${{ github.event_name }}
        run: |
          code=true
          if [ "$EVENT" = pull_request ]; then
            # The pull request's merge commit against its first parent, main: exactly what the pull request changes.
            # --no-renames lists a renamed file by both names, so a code file renamed into .changes/ still
            # counts as code (tools/gate's TestTheScopeJobSeesBothNamesOfARename holds it).
            files=$(git diff --no-renames --name-only HEAD^1 HEAD) || files=
            if [ -n "$files" ] && ! printf '%s\n' "$files" | grep -qvE '^(CHANGELOG\.md|\.changes/.+)$'; then
              code=false
            fi
          fi
          echo "changed files: ${files:-(not a pull request)}; code=$code"
          echo "code=$code" >> "$GITHUB_OUTPUT"
`
	const output = "    outputs:\n      code: ${{ steps.diff.outputs.code }}\n    steps:\n"
	scope := scopeJob(t)
	if n := strings.Count(scope, step); n != 1 {
		t.Errorf("test.yml's scope job holds its diff step %d times, and wants it once, exactly:\n%s\nThe job:\n%s", n, step, scope)
	}
	if n := strings.Count(scope, "outputs"); !strings.Contains(scope, output) || n != 2 {
		t.Errorf("test.yml's scope job names outputs %d times, and wants one output, the diff step's code, exactly:\n%s\nThe job:\n%s", n, output, scope)
	}
	if n := strings.Count(scope, "code=false"); n != 1 {
		t.Errorf("test.yml's scope job sets code=false %d times, and wants it once, in the changelog filter:\n%s", n, scope)
	}
}

// scopeJob is test.yml's scope job, from its name to the next line indented as a job is.
func scopeJob(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "test.yml"))
	if err != nil {
		t.Fatal(err)
	}
	_, job, ok := strings.Cut(string(b), "\n  scope:\n")
	if !ok {
		t.Fatal("test.yml has no scope job")
	}
	if i := regexp.MustCompile(`\n  [^ \n]`).FindStringIndex(job); i != nil {
		job = job[:i[0]+1]
	}
	return "  scope:\n" + job
}
