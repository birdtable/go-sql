package write

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// open is a new database file with an empty table of rows.
func open(t *testing.T) *sql.DB {
	t.Helper()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "rows.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE rows (n INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	return db
}

// insert is a write of the row n.
func insert(n int) txFunc {
	return func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO rows (n) VALUES (?)`, n)
		return err
	}
}

// stored is the rows the database holds, in order.
func stored(t *testing.T, db *sql.DB) []int {
	t.Helper()
	r, err := db.QueryContext(t.Context(), `SELECT n FROM rows ORDER BY n`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}()
	var out []int
	for r.Next() {
		var n int
		if err := r.Scan(&n); err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// waitFor returns once ok holds, and fails the test after 10 s.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("waited 10 s for %s", what)
		}
		runtime.Gosched()
	}
}

// unstarted is a Writer whose goroutine the test starts, so it can queue writes
// first and know they are all waiting.
func unstarted(t *testing.T, db *sql.DB, opts Options) (w *Writer, start func()) {
	t.Helper()
	w = newWriter(db, opts)
	start = sync.OnceFunc(func() { go w.run() })
	t.Cleanup(func() {
		start()
		if err := w.Close(); err != nil {
			t.Error(err)
		}
	})
	return w, start
}

// together queues every fn before the writer starts, so they are waiting at
// once, and gives each one's error in the order of fns.
func together(t *testing.T, db *sql.DB, opts Options, fns []txFunc) []error {
	t.Helper()
	w, start := unstarted(t, db, opts)
	errs := make([]error, len(fns))
	var wg sync.WaitGroup
	for i, fn := range fns {
		wg.Go(func() { errs[i] = w.Do(t.Context(), fn) })
	}
	waitFor(t, "every write to be queued", func() bool { return len(w.in) == len(fns) })
	start()
	wg.Wait()
	return errs
}

// sizes is n writes of rows 0 to n-1, and a function that gives how many of them
// each transaction held, smallest first.
func sizes(n int) ([]txFunc, func() []int) {
	var mu sync.Mutex
	held := map[*sql.Tx]int{}
	fns := make([]txFunc, n)
	for i := range fns {
		fns[i] = func(ctx context.Context, tx *sql.Tx) error {
			mu.Lock()
			held[tx]++
			mu.Unlock()
			return insert(i)(ctx, tx)
		}
	}
	return fns, func() []int {
		mu.Lock()
		defer mu.Unlock()
		var out []int
		for _, v := range held {
			out = append(out, v)
		}
		slices.Sort(out)
		return out
	}
}

// What it costs when this fails: every write is its own commit, and writers at
// once wait on each other's disk syncs.
func TestWritesWaitingAtOnceShareOneTransaction(t *testing.T) {
	t.Parallel()
	db := open(t)
	fns, held := sizes(20)
	if err := errors.Join(together(t, db, Options{}, fns)...); err != nil {
		t.Fatal(err)
	}
	if got := held(); !slices.Equal(got, []int{20}) {
		t.Errorf("20 waiting writes made transactions of %v, want one of 20", got)
	}
	if n := len(stored(t, db)); n != 20 {
		t.Errorf("%d rows landed, want 20", n)
	}
}

// What it costs when this fails: a burst of writes makes one transaction as
// large as the burst, past what the caller said the database should hold.
func TestATransactionHoldsAtMostMaxBatchWrites(t *testing.T) {
	t.Parallel()
	db := open(t)
	fns, held := sizes(7)
	if err := errors.Join(together(t, db, Options{MaxBatch: 3}, fns)...); err != nil {
		t.Fatal(err)
	}
	if got := held(); !slices.Equal(got, []int{1, 3, 3}) {
		t.Errorf("7 waiting writes with MaxBatch 3 made transactions of %v, want 1, 3 and 3", got)
	}
	if n := len(stored(t, db)); n != 7 {
		t.Errorf("%d rows landed, want 7", n)
	}
}

// What it costs when this fails: one caller's bad write loses every other
// caller's write that shared its commit.
func TestAWriteThatFailsFailsAlone(t *testing.T) {
	t.Parallel()
	db := open(t)
	bad := errors.New("the second write is refused")
	errs := together(t, db, Options{}, []txFunc{
		insert(1),
		func(ctx context.Context, tx *sql.Tx) error {
			if err := insert(2)(ctx, tx); err != nil {
				return err
			}
			return bad
		},
		insert(3),
	})
	if errs[0] != nil || !errors.Is(errs[1], bad) || errs[2] != nil {
		t.Fatalf("errors %v: want the second write's alone", errs)
	}
	if got := stored(t, db); !slices.Equal(got, []int{1, 3}) {
		t.Errorf("rows %v landed, want 1 and 3", got)
	}
}

// What it costs when this fails: a program stops and drops writes it had already
// taken, or a late write is answered as if it had landed.
func TestCloseCommitsWhatIsQueuedAndRefusesAfter(t *testing.T) {
	t.Parallel()
	db := open(t)
	// MaxBatch 1, so two writes are still queued while the first is held.
	w, start := unstarted(t, db, Options{MaxBatch: 1})
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release) // runs before unstarted's Close, which waits for the held write
	errs := make([]error, 3)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			errs[i] = w.Do(t.Context(), func(ctx context.Context, tx *sql.Tx) error {
				<-gate
				return insert(i)(ctx, tx)
			})
		})
	}
	waitFor(t, "every write to be queued", func() bool { return len(w.in) == len(errs) })
	start()
	closed := make(chan error, 1)
	go func() { closed <- w.Close() }()
	waitFor(t, "Close to refuse new writes", func() bool {
		w.mu.RLock()
		defer w.mu.RUnlock()
		return w.closed
	})
	select {
	case err := <-closed:
		t.Fatalf("Close returned %v while a queued write was still held", err)
	case <-time.After(500 * time.Millisecond):
	}
	release()
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if got := stored(t, db); !slices.Equal(got, []int{0, 1, 2}) {
		t.Errorf("rows %v when Close returned, want 0, 1 and 2", got)
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Error(err)
	}
	if err := w.Do(t.Context(), insert(9)); !errors.Is(err, ErrClosed) {
		t.Errorf("a write after Close: %v, want ErrClosed", err)
	}
	if err := w.Close(); err != nil {
		t.Errorf("a second Close: %v", err)
	}
	if n := len(stored(t, db)); n != 3 {
		t.Errorf("%d rows after the refused write, want 3", n)
	}
}

// What it costs when this fails: one caller's timeout fails the writes of every
// caller that shared its commit, or a caller that gave up is told its write was
// taken back when it was not.
func TestOneCallersContextNeverCancelsAWrite(t *testing.T) {
	t.Parallel()
	db := open(t)
	w, start := unstarted(t, db, Options{})
	live := func(n int) txFunc {
		return func(ctx context.Context, tx *sql.Tx) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			return insert(n)(ctx, tx)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	gone, stayed := make(chan error, 1), make(chan error, 1)
	go func() { gone <- w.Do(ctx, live(1)) }()
	go func() { stayed <- w.Do(t.Context(), live(2)) }()
	waitFor(t, "both writes to be queued", func() bool { return len(w.in) == 2 })
	cancel()
	if err := <-gone; !errors.Is(err, context.Canceled) {
		t.Errorf("the caller that stopped waiting: %v, want context.Canceled", err)
	}
	start()
	if err := <-stayed; err != nil {
		t.Errorf("the caller that waited: %v", err)
	}
	if got := stored(t, db); !slices.Equal(got, []int{1, 2}) {
		t.Errorf("rows %v landed, want 1 and 2: a queued write is committed with the rest", got)
	}
}

// What it costs when this fails: a command that timed out before it queued still
// writes, and says it did not.
func TestAWriteWhoseCallerGaveUpIsNotMade(t *testing.T) {
	t.Parallel()
	db := open(t)
	w := New(db, Options{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	// Many times over: a Do that queued an ended write would pick between
	// queueing it and answering ctx at random.
	for i := range 100 {
		if err := w.Do(ctx, insert(i)); !errors.Is(err, context.Canceled) {
			t.Fatalf("a cancelled write: %v, want context.Canceled", err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if got := stored(t, db); len(got) != 0 {
		t.Errorf("rows %v landed from cancelled writes", got)
	}
}

// What it costs when this fails: a write is lost or made twice when many
// goroutines write at the same moment.
func TestWritersAtOnceAllLand(t *testing.T) {
	t.Parallel()
	db := open(t)
	w := New(db, Options{})
	t.Cleanup(func() {
		if err := w.Close(); err != nil {
			t.Error(err)
		}
	})
	const writers, each = 50, 20
	fns, held := sizes(writers * each)
	errs := make([]error, writers*each)
	var wg sync.WaitGroup
	for a := range writers {
		wg.Go(func() {
			for i := a * each; i < (a+1)*each; i++ {
				errs[i] = w.Do(t.Context(), fns[i])
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	got := stored(t, db)
	if len(got) != writers*each || len(slices.Compact(got)) != writers*each {
		t.Errorf("%d rows landed, want each of %d once", len(got), writers*each)
	}
	if n := len(held()); n > writers*each {
		t.Errorf("%d transactions for %d writes", n, writers*each)
	}
}

// What it costs when this fails: a caller that leaves MaxBatch unset, or sets
// it below zero, gets transactions of another size than the package says.
func TestZeroOrLessMaxBatchIsDefaultMaxBatch(t *testing.T) {
	t.Parallel()
	if DefaultMaxBatch != 256 {
		t.Errorf("DefaultMaxBatch is %d, want 256", DefaultMaxBatch)
	}
	db := open(t)
	for _, n := range []int{0, -1} {
		if got := newWriter(db, Options{MaxBatch: n}).batch; got != DefaultMaxBatch {
			t.Errorf("MaxBatch %d batches %d writes, want %d", n, got, DefaultMaxBatch)
		}
	}
}
