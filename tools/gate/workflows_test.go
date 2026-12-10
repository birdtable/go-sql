package main

import (
	"encoding/json"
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
// one output, the diff step's code, and its one code=false, the filter's: the changelog and images
// outside testdata/ alone.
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
            # Not code: the changelog, and an image by its extension, unless it is under testdata/, where a test
            # may read it. Each grep reads a here-string, not a pipe: grep -q stops at the first match, and under
            # pipefail a printf left writing would fail the pipe. Only exit 1, no line matched, from both greps
            # skips: a grep that fails exits 2 and leaves code=true (TestTheScopeStepFindsCodeInALongFileList).
            other=0
            grep -qvE '^(CHANGELOG\.md|\.changes/.+|.+\.(svg|png|jpe?g|gif|webp))$' <<<"$files" || other=$?
            fixture=0
            grep -qE '(^|/)testdata/' <<<"$files" || fixture=$?
            if [ -n "$files" ] && [ "$other" = 1 ] && [ "$fixture" = 1 ]; then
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
// A filter that reads any image as no code, or grep's exit 2 as "no code path", passes a code change
// the same way; one that reads no image as no code runs every job on a change of marks alone, and
// verdict waits on the slowest runner for a change no test reads.
//
// The test runs the step's own script from test.yml as the job does, with git as a bash function in
// front of it that prints a file list, and reads the code the step writes to GITHUB_OUTPUT. Beside
// the long lists: docs/mark's five marks, alone or with CHANGELOG.md, and an image of each kind
// outside testdata/ want false; an image beside a code path, an image under testdata/, a Go file
// named x.svg.go or docs/mark.go, a Go or text file in docs/mark/, and the marks with grep failing,
// through a grep function in front of the script that exits 2 when GREP_FAILS is set, want true.
func TestTheScopeStepFindsCodeInALongFileList(t *testing.T) {
	t.Parallel()
	_, step, ok := strings.Cut(scopeJob(t), "\n        run: |\n")
	if !ok {
		t.Fatal("test.yml's scope job has no run: | step")
	}
	var script strings.Builder
	script.WriteString(`git() { printf '%s\n' "$(<"$FILES")"; }` + "\n")
	script.WriteString(`grep() { if [ -n "${GREP_FAILS-}" ]; then return 2; fi; command grep "$@"; }` + "\n")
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
	marks := "docs/mark/go-sql-banner-dark.svg\ndocs/mark/go-sql-banner-light.svg\ndocs/mark/go-sql-dark.svg\n" +
		"docs/mark/go-sql-light.svg\ndocs/mark/go-sql-small.svg"
	for _, c := range []struct {
		name, files, code string
		grepFails         bool
	}{
		{"one code path, then ten thousand changelog paths", "ddl/ddl.go\n" + long, "true", false},
		{"ten thousand changelog paths, then one code path", long + "\nddl/ddl.go", "true", false},
		{"one code path alone", "ddl/ddl.go", "true", false},
		{"ten thousand changelog paths and CHANGELOG.md", long + "\nCHANGELOG.md", "false", false},
		{"no path", "", "true", false},
		{"docs/mark's five marks", marks, "false", false},
		{"docs/mark's five marks and CHANGELOG.md", marks + "\nCHANGELOG.md", "false", false},
		{"an image of each kind outside testdata/", "a.svg\nb/c.png\nd.jpg\ne/f.jpeg\ng.gif\nh/i.webp", "false", false},
		{"an SVG and one code path", "docs/mark/go-sql-light.svg\nddl/ddl.go", "true", false},
		{"an image under testdata/", "ddl/testdata/golden.png", "true", false},
		{"a Go file named x.svg.go", "x.svg.go", "true", false},
		{"a Go file named docs/mark.go", "docs/mark.go", "true", false},
		{"a Go file in docs/mark/", "docs/mark/x.go", "true", false},
		{"a text file in docs/mark/", "docs/mark/README.md", "true", false},
		{"docs/mark's five marks, with grep failing", marks, "true", true},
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
			if c.grepFails {
				cmd.Env = append(cmd.Env, "GREP_FAILS=1")
			}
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
	return testJob(t, "scope")
}

// testJob is the job of test.yml that name names, from its name to the next line indented as a job
// is.
func testJob(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "test.yml"))
	if err != nil {
		t.Fatal(err)
	}
	_, job, ok := strings.Cut(string(b), "\n  "+name+":\n")
	if !ok {
		t.Fatalf("test.yml has no %s job", name)
	}
	if i := regexp.MustCompile(`\n  [^ \n]`).FindStringIndex(job); i != nil {
		job = job[:i[0]+1]
	}
	return "  " + name + ":\n" + job
}

// TestTheCiCallRunsEverythingOnTheFilesTestsRead holds the ci job's tree-wide list to api/** and
// hooks/**, the files tests read from outside their own package.
//
// What it costs when this fails: under select: module, a file outside every package runs no test,
// so a pull request that changes api/contract.txt alone (or adds a file to hooks/) lands green
// without internal/contract's test of the contract (or internal/hookfiles' test of hooks/), and the
// next code change goes red for it.
func TestTheCiCallRunsEverythingOnTheFilesTestsRead(t *testing.T) {
	t.Parallel()
	_, list, ok := strings.Cut(testJob(t, "ci"), "\n      tree-wide: |\n")
	if !ok {
		t.Fatal("test.yml's ci job sets no tree-wide list: a change to api/ or hooks/ alone runs no test")
	}
	globs := map[string]bool{}
	for line := range strings.Lines(list) {
		if !strings.HasPrefix(line, "        ") {
			break
		}
		globs[strings.TrimSpace(line)] = true
	}
	for _, want := range []string{"api/**", "hooks/**"} {
		if !globs[want] {
			t.Errorf("test.yml's ci job's tree-wide list lacks %s, so a change there alone runs no test that reads it; it holds %v", want, globs)
		}
	}
}

// TestTheMacOSLegRunsTheDuckDBStep holds the DuckDB step on macOS to ci's macOS leg: the ci job's
// leg-script runs .github/duckdb.sh on macos-latest, macos is always, the databases job runs the
// same script on Linux, and the script tests both DuckDB test modules.
//
// What it costs when this fails: the DuckDB driver's cgo build on darwin goes untested, as ddl's
// and migrate's statements in DuckDB on a Mac do, and a pull request that breaks either there lands
// green. With macos auto or label, the step runs only on a pull request whose os holds macOS, so
// one that changes ddl alone lands without it.
func TestTheMacOSLegRunsTheDuckDBStep(t *testing.T) {
	t.Parallel()
	const script = ".github/duckdb.sh"
	ci := testJob(t, "ci")
	_, rest, ok := strings.Cut(ci, "\n      leg-script: ")
	if !ok {
		t.Fatal("test.yml's ci job sets no leg-script: ci's macOS leg runs no DuckDB step")
	}
	value, _, _ := strings.Cut(rest, "\n")
	var legs map[string]string
	if err := json.Unmarshal([]byte(strings.Trim(value, "'")), &legs); err != nil {
		t.Fatalf("test.yml's ci job's leg-script %s is not a JSON object of runner to script: %v", value, err)
	}
	if legs["macos-latest"] != script {
		t.Errorf("test.yml's ci job's leg-script runs %q on macos-latest, not %s: the DuckDB step does not run on macOS", legs["macos-latest"], script)
	}
	if !strings.Contains(ci, "\n      macos: always\n") {
		t.Error("test.yml's ci job does not set macos: always: with auto or label, the DuckDB step on macOS runs only on a pull request whose os holds macOS")
	}
	if !strings.Contains(testJob(t, "databases"), "\n        run: bash "+script+"\n") {
		t.Errorf("test.yml's databases job does not run %s: Linux and macOS run different DuckDB steps", script)
	}
	b, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(script)))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ddl/duckdbtest", "migrate/duckdbtest", `go -C "$module" test`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("%s does not hold %s: the DuckDB step tests less than both modules", script, want)
		}
	}
}
