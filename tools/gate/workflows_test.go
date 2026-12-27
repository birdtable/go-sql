package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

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

// TestBothWorkflowsRunThePrepareScript holds the calls of birdtable/ci in test.yml and release-tier.yml
// to .github/ci/prepare.sh as their prepare step.
//
// What it costs when this fails: the pinned tools are downloaded by the members that run them, side
// by side, and a module proxy that fails for a moment turns one of them red.
func TestBothWorkflowsRunThePrepareScript(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"test.yml", "release-tier.yml"} {
		b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", name))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "\n      prepare: .github/ci/prepare.sh\n") {
			t.Errorf("%s does not name .github/ci/prepare.sh as its prepare step", name)
		}
	}
}

// TestTheMacOSLegRunsTheDuckDBStep holds the DuckDB step on macOS to ci's macOS leg: the ci job's
// leg-script runs .github/duckdb.sh on macos-latest, macos is always, task ci-databases, one of the
// ci job's extra-checks, runs the same script on Linux, and the script tests both DuckDB test modules.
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
	if !strings.Contains(ci, `{"task":"ci-databases"`) {
		t.Error("test.yml's ci job runs no ci-databases among its extra-checks")
	}
	taskfile, err := os.ReadFile(filepath.Join("..", "..", "Taskfile.yml"))
	if err != nil {
		t.Fatal(err)
	}
	_, task, _ := strings.Cut(strings.ReplaceAll(string(taskfile), "\r\n", "\n"), "\n  ci-databases:\n")
	if i := regexp.MustCompile(`\n  [^ \n]`).FindStringIndex(task); i != nil {
		task = task[:i[0]]
	}
	if !strings.Contains(task, "bash "+script+"\n") {
		t.Errorf("task ci-databases does not run %s: Linux and macOS run different DuckDB steps", script)
	}
	b, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(script)))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ddl/duckdbtest", "migrate/duckdbtest", "query/duckdbtest", "load/duckdbtest", `go -C "$module" test`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("%s does not hold %s: the DuckDB step tests less than the four modules", script, want)
		}
	}
	const windows = ".github/duckdb-windows.sh"
	if legs["windows-latest"] != windows {
		t.Errorf("test.yml's ci job's leg-script runs %q on windows-latest, not %s: query's promise of Windows goes untested", legs["windows-latest"], windows)
	}
	w, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(windows)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(w), "go -C query/duckdbtest test") {
		t.Errorf("%s does not test query/duckdbtest", windows)
	}
}
