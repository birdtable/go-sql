package main

import (
	"fmt"
	"os"
	"os/exec"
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
            # A here-string, not a pipe: grep -q stops at the first code path, and under pipefail a printf
            # left writing would fail the pipe, read as changelog only (TestTheScopeStepFindsCodeInALongFileList).
            if [ -n "$files" ] && ! grep -qvE '^(CHANGELOG\.md|\.changes/.+)$' <<<"$files"; then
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

// What it costs when this fails: test.yml's scope step runs under bash -e -o pipefail, as every
// bash step does. A filter that pipes the file list into grep -q fails open: grep stops at the
// first code path, the printf left writing the rest dies on the closed pipe, pipefail makes the
// pipeline fail, and its ! reads that as a changelog-only change. A pull request with one code
// path among a few thousand others would then run no test and no checks, and verdict would pass it.
//
// The test runs the step's own script from test.yml as the job does, with git as a bash function in
// front of it that prints a file list, and reads the code the step writes to GITHUB_OUTPUT.
func TestTheScopeStepFindsCodeInALongFileList(t *testing.T) {
	t.Parallel()
	_, step, ok := strings.Cut(scopeJob(t), "\n        run: |\n")
	if !ok {
		t.Fatal("test.yml's scope job has no run: | step")
	}
	var script strings.Builder
	script.WriteString(`git() { printf '%s\n' "$(<"$FILES")"; }` + "\n")
	for line := range strings.Lines(step) {
		body, ok := strings.CutPrefix(line, "          ")
		if !ok && strings.TrimSpace(line) != "" {
			break
		}
		script.WriteString(body)
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatalf("bash, which runs the scope step on its runner: %v", err)
	}
	changelog := make([]string, 10000)
	for i := range changelog {
		changelog[i] = fmt.Sprintf(".changes/unreleased/Fixed-%05d.yaml", i)
	}
	long := strings.Join(changelog, "\n")
	for _, c := range []struct {
		name, files, code string
	}{
		{"one code path, then ten thousand changelog paths", "ddl/ddl.go\n" + long, "true"},
		{"ten thousand changelog paths, then one code path", long + "\nddl/ddl.go", "true"},
		{"one code path alone", "ddl/ddl.go", "true"},
		{"ten thousand changelog paths and CHANGELOG.md", long + "\nCHANGELOG.md", "false"},
		{"no path", "", "true"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			files, out := filepath.Join(dir, "files"), filepath.Join(dir, "output")
			if err := os.WriteFile(files, []byte(c.files), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), bash, "--noprofile", "--norc", "-e", "-o", "pipefail", "-c", script.String())
			cmd.Env = append(os.Environ(), "EVENT=pull_request", "FILES="+filepath.ToSlash(files), "GITHUB_OUTPUT="+filepath.ToSlash(out))
			log, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("the scope step exits %v, and wants 0; its last output: %s", err, tail(log))
			}
			got, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			if want := "code=" + c.code + "\n"; string(got) != want {
				t.Errorf("the scope step writes %q to GITHUB_OUTPUT, and wants %q; its last output: %s", got, want, tail(log))
			}
		})
	}
}

// tail is the last 200 bytes of a step's output, enough to read past the file list it echoes.
func tail(b []byte) string {
	return string(b[max(0, len(b)-200):])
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
