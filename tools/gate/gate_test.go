package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// What it costs when this fails: a step given a word it does not know, or arguments it does not
// take, passes and checks nothing.
func TestRunRefusesAStepOrArgumentsItDoesNotKnow(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{nil, {"nope"}, {"lint", "x"}, {"layers", "x"}, {"notice-check", "x"}, {"contract", "x"}, {"build", "x"}, {"lint-gate", "x"}} {
		var out, errs bytes.Buffer
		if code := run(context.Background(), args, &out, &errs); code != 2 {
			t.Errorf("run(%q) exited %d, and want 2: %s%s", args, code, &out, &errs)
		}
	}
}

// failing is a stream whose every write fails, as a closed pipe's or a full disk's does.
type failing struct{}

func (failing) Write([]byte) (int, error) { return 0, errors.New("planted: the stream is closed") }

// What it costs when this fails: a step that held passes though a line it wrote, its verdict or its
// reason, was never written, so tools/gate's unchecked prints would let a lost line pass.
func TestALineTheGateCouldNotWriteTurnsItsExitRed(t *testing.T) {
	t.Parallel()
	all := map[string]step{
		"say": func(_ context.Context, _ []string, stdout, stderr io.Writer) error {
			fmt.Fprintln(stdout, "out")
			fmt.Fprintln(stderr, "err")
			return nil
		},
		"red":   func(context.Context, []string, io.Writer, io.Writer) error { return errRed },
		"usage": func(context.Context, []string, io.Writer, io.Writer) error { return errUsage },
	}
	for _, c := range []struct {
		name           string
		step           string
		stdout, stderr func(*bytes.Buffer) io.Writer
		want           int
		said           string
	}{
		{"both written", "say", buf, buf, 0, ""},
		{"stdout lost", "say", fail, buf, 1, "a line to stdout was not written"},
		{"stderr lost", "say", buf, fail, 1, ""},
		{"red stays red", "red", fail, fail, 1, ""},
		{"usage stays usage", "usage", fail, fail, 2, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var out, errs bytes.Buffer
			if code := runSteps(context.Background(), all, []string{c.step}, c.stdout(&out), c.stderr(&errs)); code != c.want {
				t.Errorf("runSteps exited %d, and want %d: %s%s", code, c.want, &out, &errs)
			}
			if !strings.Contains(errs.String(), c.said) {
				t.Errorf("stderr is %q, and want it to say %q", &errs, c.said)
			}
		})
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "stream"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	if got := child(&kept{w: f}); got != io.Writer(f) {
		t.Errorf("child of a kept file is %T, and want the file itself", got)
	}
	var b bytes.Buffer
	if k := (&kept{w: &b}); child(k) != io.Writer(k) {
		t.Error("child of a kept buffer is not the kept writer")
	}
}

func buf(b *bytes.Buffer) io.Writer { return b }

func fail(*bytes.Buffer) io.Writer { return failing{} }

func TestLayersReadsTheWantLinesRowsAndRules(t *testing.T) {
	t.Parallel()
	fsys := fstest.MapFS{
		"gate/layers/testdata/proc/plant.go":       {Data: []byte("package proc\n\nimport (\n\t_ \"x/load\" // want layers-proc\n)\n")},
		"gate/layers/testdata/proc/plant_test.go":  {Data: []byte("package proc\n\nimport _ \"x/sandbox\" // want layers-proc-tests\n")},
		"gate/layers/testdata/norow/plant.go":      {Data: []byte("package norow\r\n\r\nimport _ \"x\" // want layers-no-row\r\n")},
		"gate/layers/testdata/internal/a/plant.go": {Data: []byte("package a\n\nimport _ \"y\" // a comment // want layers-internal/a\n")},
		"gate/layers/testdata/README":              {Data: []byte("// want nothing, not Go\n")},
	}
	want, err := wants(fsys, plants)
	if err != nil {
		t.Fatal(err)
	}
	if w := []string{
		"gate/layers/testdata/internal/a/plant.go:3 layers-internal/a",
		"gate/layers/testdata/norow/plant.go:3 layers-no-row",
		"gate/layers/testdata/proc/plant.go:4 layers-proc",
		"gate/layers/testdata/proc/plant_test.go:3 layers-proc-tests",
	}; !slices.Equal(want, w) {
		t.Errorf("wants are %q, and want %q", want, w)
	}
	if got, w := planted(folders(want)), []string{"internal/a", "proc"}; !slices.Equal(got, w) {
		t.Errorf("planted is %q, and want %q", got, w)
	}
	if got, w := rows("rows:\n  - path: proc\n  - path: internal/a\r\n    allow: [x]\n"), []string{"internal/a", "proc"}; !slices.Equal(got, w) {
		t.Errorf("rows are %q, and want %q", got, w)
	}
	golangci := strings.Join([]string{
		"linters:",
		"  settings:",
		"    depguard:",
		"      rules:",
		"        layers-proc:",
		"        layers-proc-tests:",
		"        layers-internal/a:",
		"        layers-internal/a-tests:",
		"        layers-no-row:",
		"          files:",
		`            - "!**/proc/*.go"`,
		`            - "!**/internal/a/*.go"`,
		"        owner-exec:",
		"",
	}, "\n")
	code, tests, norow := rules(golangci)
	for _, c := range []struct {
		name      string
		got, want []string
	}{
		{"code", code, []string{"internal/a", "proc"}},
		{"tests", tests, []string{"internal/a", "proc"}},
		{"norow", norow, []string{"internal/a", "proc"}},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s rules are %q, and want %q", c.name, c.got, c.want)
		}
	}
	out := "level=info msg=x\n" +
		`gate\layers\testdata\proc\plant.go:4:4: import 'x/load' is not allowed from list 'layers-proc' (depguard)` + "\r\n" +
		"gate/layers/testdata/norow/plant.go:3:8: import 'x' is not allowed from list 'layers-no-row' (depguard)\n" +
		"gate/layers/testdata/proc/plant.go:9:1: some other linter\n" +
		"2 issues:\n"
	if got, w := issues(out), []string{
		"gate/layers/testdata/norow/plant.go:3 layers-no-row",
		"gate/layers/testdata/proc/plant.go:4 layers-proc",
	}; !slices.Equal(got, w) {
		t.Errorf("issues are %q, and want %q", got, w)
	}
	var errs bytes.Buffer
	if err := differ(&errs, "x", "want", []string{"a"}, "got", []string{"a", "b"}); err == nil || !strings.Contains(errs.String(), "got:\na\nb\n") {
		t.Errorf("differ on unequal lists is %v and said %q, and want errRed and both lists", err, &errs)
	}
	if err := differ(&errs, "x", "want", []string{"a"}, "got", []string{"a"}); err != nil {
		t.Errorf("differ on equal lists is %v, and want nil", err)
	}
}
