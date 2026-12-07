package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// contractStep holds api/contract.txt to the last tag's, tags on HEAD itself aside, so a tagged
// commit is held to the tag before it: a line the tag's index had and the tree's
// lacks is red unless api/breaks/<tag>.contract.txt lists it, as internal/contract/removed judges.
// Only git's own answers that no tag is there, and a tag whose tree has no index, pass with a line
// that says so; any other failure of git is red, and a shallow clone is red, as its last tag may be
// one it never fetched.
func contractStep(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if err := noArgs("contract", args, stderr); err != nil {
		return err
	}
	shallow, err := git(ctx, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return err
	}
	if strings.TrimSpace(shallow) != "false" {
		fmt.Fprintln(stderr, "contract: the clone is shallow, so its last tag may be one it never fetched")
		return errRed
	}
	base, err := lastTag(ctx)
	if err != nil {
		return err
	}
	if base == "" {
		fmt.Fprintln(stdout, "contract: no earlier tag, so no line can have been taken back")
		return nil
	}
	listed, err := git(ctx, "ls-tree", "--name-only", base, "--", "api/contract.txt")
	if err != nil {
		return err
	}
	if strings.TrimSpace(listed) == "" {
		fmt.Fprintf(stdout, "contract: %s has no api/contract.txt, so no line can have been taken back\n", base)
		return nil
	}
	old, err := git(ctx, "show", base+":api/contract.txt")
	if err != nil {
		return err
	}
	api, err := os.OpenRoot("api")
	if err != nil {
		return err
	}
	defer closeRoot(api, stderr)
	declared, err := api.ReadFile("breaks/" + base + ".contract.txt")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir, err := os.MkdirTemp("", "go-sql-gate-contract-")
	if err != nil {
		return err
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			fmt.Fprintf(stderr, "gate: the contract's folder is left behind: %v\n", err)
		}
	}()
	temp, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer closeRoot(temp, stderr)
	if err := temp.WriteFile("old", []byte(old), 0o600); err != nil {
		return err
	}
	if err := temp.WriteFile("declared", declared, 0o600); err != nil {
		return err
	}
	files := []string{filepath.Join(dir, "old"), filepath.Join("api", "contract.txt"), filepath.Join(dir, "declared")}
	c := command(ctx, []string{"CGO_ENABLED=0"}, "go", append([]string{"run", "./internal/contract/removed", base}, files...)...)
	c.Stdout, c.Stderr = child(stdout), child(stderr)
	if err := c.Run(); err != nil {
		return errRed
	}
	fmt.Fprintf(stdout, "contract: no line of %s's index is gone unlisted\n", base)
	return nil
}

// lastTag is the nearest v tag behind HEAD that is not on HEAD itself, or "" where git answers that
// there is none.
func lastTag(ctx context.Context) (string, error) {
	here, err := git(ctx, "tag", "--list", "--points-at", "HEAD", "v*")
	if err != nil {
		return "", err
	}
	describe := []string{"describe", "--tags", "--abbrev=0", "--match", "v*"}
	for tag := range strings.FieldsSeq(here) {
		describe = append(describe, "--exclude", tag)
	}
	base, err := git(ctx, describe...)
	if err != nil {
		if strings.Contains(err.Error(), "No names found") || strings.Contains(err.Error(), "No tags can describe") {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(base), nil
}

// closeRoot closes a folder the step opened, and says so if it cannot.
func closeRoot(r *os.Root, stderr io.Writer) {
	if err := r.Close(); err != nil {
		fmt.Fprintf(stderr, "gate: the contract step left a folder open: %v\n", err)
	}
}

// git is git's stdout for args at the top, in the C locale, so its words are the ones read here; a
// failure carries what it said on stderr.
func git(ctx context.Context, args ...string) (string, error) {
	c := command(ctx, []string{"LC_ALL=C"}, "git", args...)
	var said strings.Builder
	c.Stderr = &said
	out, err := c.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(said.String()))
	}
	return string(out), nil
}
