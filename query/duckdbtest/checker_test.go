package duckdbtest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/birdtable/go-sql/query"
)

// checker is a Checker closed when the test ends.
func checker(t *testing.T) *query.Checker {
	t.Helper()
	c, err := query.NewChecker(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	})
	return c
}

// What it costs when this fails: a Checker is less strict than OneSelect, or
// what one query held changes the answer for the next.
func TestACheckerJudgesEachQueryAsOneSelectDoes(t *testing.T) {
	t.Parallel()
	c := checker(t)
	qs := guardInputs()
	want := make(map[string]string, len(qs))
	for _, q := range qs {
		want[q] = fmt.Sprint(query.OneSelect(t.Context(), q))
	}
	back := slices.Clone(qs)
	slices.Reverse(back)
	// Each query is judged after every other one, in one order or the other.
	for _, q := range append(slices.Clone(qs), back...) {
		if got := fmt.Sprint(c.OneSelect(t.Context(), q)); got != want[q] {
			t.Errorf("%q: the Checker gives %s, OneSelect %s", q, got, want[q])
		}
		if err := c.OneSelect(t.Context(), `SELECT 1`); err != nil {
			t.Errorf("SELECT 1 after %q: %v, want it taken", q, err)
		}
		if err := c.OneSelect(t.Context(), `SELECT 1; SELECT 2`); !errors.Is(err, query.ErrNotOneSelect) {
			t.Errorf("two statements after %q: %v, want ErrNotOneSelect", q, err)
		}
	}
}

// What it costs when this fails: goroutines that share a Checker get each
// other's answers.
func TestACheckerAnswersManyGoroutines(t *testing.T) {
	t.Parallel()
	c := checker(t)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for n := range 20 {
				q, refused := fmt.Sprintf(`SELECT %d`, n), (i+n)%2 == 0
				if refused {
					q = fmt.Sprintf(`WITH d AS (DELETE FROM t RETURNING n) SELECT %d FROM d`, n)
				}
				if err := c.OneSelect(t.Context(), q); errors.Is(err, query.ErrNotOneSelect) != refused || !refused && err != nil {
					t.Errorf("%s: %v, want refused %v", q, err, refused)
				}
			}
		})
	}
	wg.Wait()
}

// What it costs when this fails: a query past its deadline, or the end of
// the context a Checker was opened under, ends the Checker with it.
func TestACheckersDeadlinesAreEachQuerysOwn(t *testing.T) {
	t.Parallel()
	past, cancelPast := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancelPast()
	if c, err := query.NewChecker(past); !errors.Is(err, context.DeadlineExceeded) || c != nil {
		t.Errorf("NewChecker past its deadline: %v, %v, want none and context.DeadlineExceeded", c, err)
	}
	opening, cancel := context.WithCancel(t.Context())
	c, err := query.NewChecker(opening)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.OneSelect(t.Context(), `SELECT 1`); err != nil {
		t.Errorf("after the opening's context ended: %v, want SELECT 1 taken", err)
	}
	if err := c.OneSelect(past, `SELECT 1`); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a query past its deadline: %v, want context.DeadlineExceeded", err)
	}
	if err := c.OneSelect(t.Context(), `SELECT 1`); err != nil {
		t.Errorf("after a query past its deadline: %v, want SELECT 1 taken", err)
	}
	if err := c.Close(); err != nil {
		t.Error(err)
	}
}

// What it costs when this fails: a query handed to a closed Checker is
// answered, or fails with an error the caller cannot tell from a refusal.
func TestAClosedCheckerAnswersErrClosed(t *testing.T) {
	t.Parallel()
	c, err := query.NewChecker(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		if err := c.OneSelect(t.Context(), `SELECT 1`); !errors.Is(err, query.ErrClosed) {
			t.Errorf("after Close: %v, want ErrClosed", err)
		}
	}
}
