//go:build !windows

// Not built on Windows: the go the test puts first on PATH is a /bin/sh script, which Windows does
// not start by that name. prepare.sh has no branch by system, and CI's Windows jobs run it.

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// callsGo is a go that adds its arguments, one call a line, to the file $GO_CALLS names, and fails
// the call whose last argument is $GO_FAILS.
const callsGo = `#!/bin/sh
echo "$*" >> "$GO_CALLS"
for last; do :; done
[ "$last" != "$GO_FAILS" ]
`

// prepare runs .github/ci/prepare.sh at the repository's top as the job named job, with callsGo
// first on PATH, and gives go's calls, the script's output and its error.
func prepare(t *testing.T, job, fails string) (calls []string, out string, err error) {
	t.Helper()
	dir := t.TempDir()
	// Held so that no program another test starts inherits the file open to write, which would make
	// its own start fail as "text file busy".
	syscall.ForkLock.RLock()
	errWrite := os.WriteFile(filepath.Join(dir, "go"), []byte(callsGo), 0o700)
	syscall.ForkLock.RUnlock()
	if errWrite != nil {
		t.Fatal(errWrite)
	}
	log := filepath.Join(dir, "calls")
	c := exec.CommandContext(t.Context(), "bash", ".github/ci/prepare.sh")
	c.Dir = filepath.Join("..", "..")
	c.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"LC_ALL=C", "GITHUB_JOB="+job, "GO_CALLS="+log, "GO_FAILS="+fails)
	b, err := c.CombinedOutput()
	got, errRead := os.ReadFile(log)
	if errRead != nil && !errors.Is(errRead, os.ErrNotExist) {
		t.Fatal(errRead)
	}
	return slices.Collect(strings.Lines(string(got))), string(b), err
}

// TestThePrepareScriptDownloadsEachPinnedTool runs .github/ci/prepare.sh with a stand-in go. In an
// extra-check job it downloads the modules of go.mod, of tools/gate and of each tools/<tool>.mod, the
// one way a task reaches a tool, and nothing else; in any other job it calls go never. A download
// that fails ends it red by name, with no second try and no later download.
//
// What it costs when this fails: a tool is downloaded by the member that runs it, beside every other
// member, and a module proxy that fails for a moment turns a release's tier red there.
func TestThePrepareScriptDownloadsEachPinnedTool(t *testing.T) {
	t.Parallel()
	mods, err := filepath.Glob(filepath.Join("..", "*.mod"))
	if err != nil || len(mods) == 0 {
		t.Fatalf("tools/ holds no <tool>.mod: %v", err)
	}
	all := []string{"mod download\n", "-C tools/gate mod download\n"}
	for _, m := range mods {
		all = append(all, "mod download -modfile=tools/"+filepath.Base(m)+"\n")
	}
	last := strings.TrimPrefix(strings.TrimSpace(all[len(all)-2]), "mod download ")
	for _, c := range []struct {
		name, job, fails string
		want             []string
		said             string
	}{
		{"a job that runs a task", "extra-check", "", all, "all of them"},
		{"the same on macOS", "extra-check-macos", "", all, "all of them"},
		{"a job that runs none", "unit", "", nil, "nothing to download"},
		{"a tool that does not download", "extra-check", last, all[:len(all)-1], "the modules of " + strings.TrimPrefix(last, "-modfile=") + " did not download"},
	} {
		got, out, errRun := prepare(t, c.job, c.fails)
		if (errRun != nil) != (c.fails != "") {
			t.Errorf("%s: prepare.sh ends with %v:\n%s", c.name, errRun, out)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: prepare.sh calls go with\n%swant\n%s", c.name, strings.Join(got, ""), strings.Join(c.want, ""))
		}
		if !strings.Contains(out, c.said) {
			t.Errorf("%s: prepare.sh does not say %q:\n%s", c.name, c.said, out)
		}
	}
}
