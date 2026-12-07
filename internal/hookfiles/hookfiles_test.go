package hookfiles

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// root is the module's root, two folders up from this package's.
const root = "../.."

// hook is the one hook the folder holds, by its name, and tier the file beside it that the hook runner
// runs by path, which git calls as no hook.
const (
	hook = "pre-push"
	tier = "pre-push-tier"
)

// plant is what a row of TestStraysRefuses puts in its hooks folder: regular files, folders, and
// links to a regular file outside it, each by name.
type plant struct {
	files   []string
	folders []string
	links   []string
}

// row is one case of TestStraysRefuses: the folder it plants, and the entries strays must name.
type row struct {
	name  string
	plant plant
	want  []string
}

// strays is each entry of dir that git could run as a hook, or that holds a place a hook could take,
// other than hook and tier as regular files, as "<name> (<kind>)", in the folder's order, then
// "<name> (missing)" for each of the two that is gone. An entry is read by Lstat, so a link is a
// link, whatever it points at.
func strays(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	named := map[string]bool{}
	for _, e := range entries {
		kind := "file"
		switch t := e.Type(); {
		case t.IsDir():
			kind = "folder"
		case t&os.ModeSymlink != 0:
			kind = "link"
		case !t.IsRegular():
			kind = "special"
		}
		if n := e.Name(); n == hook || n == tier {
			named[n] = true
			if kind == "file" {
				continue
			}
		}
		out = append(out, e.Name()+" ("+kind+")")
	}
	for _, n := range []string{hook, tier} {
		if !named[n] {
			out = append(out, n+" (missing)")
		}
	}
	return out, nil
}

// TestHooksHoldThePushHookAndItsTier lists the module's hooks folder as the checkout has it and wants
// pre-push and pre-push-tier alone, each a regular file.
func TestHooksHoldThePushHookAndItsTier(t *testing.T) {
	t.Parallel()
	got, err := strays(filepath.Join(root, "hooks"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("hooks/ does not hold %s and %s alone, as regular files: %q. git runs each hook in hooks/ "+
			"from the checked-out tree in a clone whose core.hooksPath is that folder, and task hooks installs "+
			"main's, so a hook added here can run on checkout, merge or rebase", hook, tier, got)
	}
}

// TestStraysRefuses plants a hooks folder for each row and wants strays to name exactly the entries
// the row lists: each hook git runs on checkout, merge, rebase or commit, a dotfile, a folder and a
// pre-push or pre-push-tier that is gone or a folder are each red, and the two files alone are not.
// linkRows adds the link rows on each system where they can be planted.
func TestStraysRefuses(t *testing.T) {
	t.Parallel()
	rows := []row{
		{"the two files alone", plant{files: []string{hook, tier}}, nil},
		{"post-checkout", plant{files: []string{hook, tier, "post-checkout"}}, []string{"post-checkout (file)"}},
		{"post-merge", plant{files: []string{hook, tier, "post-merge"}}, []string{"post-merge (file)"}},
		{"post-rewrite", plant{files: []string{hook, tier, "post-rewrite"}}, []string{"post-rewrite (file)"}},
		{"pre-commit", plant{files: []string{hook, tier, "pre-commit"}}, []string{"pre-commit (file)"}},
		{"a name in another case", plant{files: []string{hook, tier, "Post-Checkout"}}, []string{"Post-Checkout (file)"}},
		{"a dotfile", plant{files: []string{hook, tier, ".post-checkout"}}, []string{".post-checkout (file)"}},
		{"a folder", plant{files: []string{hook, tier}, folders: []string{"post-checkout"}}, []string{"post-checkout (folder)"}},
		{"pre-push gone", plant{files: []string{tier, "post-checkout"}}, []string{"post-checkout (file)", hook + " (missing)"}},
		{"pre-push-tier gone", plant{files: []string{hook}}, []string{tier + " (missing)"}},
		{"pre-push a folder", plant{files: []string{tier}, folders: []string{hook}}, []string{hook + " (folder)"}},
		{"pre-push-tier a folder", plant{files: []string{hook}, folders: []string{tier}}, []string{tier + " (folder)"}},
		{"empty", plant{}, []string{hook + " (missing)", tier + " (missing)"}},
	}
	rows = append(rows, linkRows()...)
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for _, name := range r.plant.files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range r.plant.folders {
				if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range r.plant.links {
				target := filepath.Join(t.TempDir(), "elsewhere")
				if err := os.WriteFile(target, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
			}
			got, err := strays(dir)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, r.want) {
				t.Errorf("strays = %q, want %q", got, r.want)
			}
		})
	}
}
