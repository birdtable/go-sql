package write

import (
	"context"
	"database/sql"
	"errors"
	"sync"
)

// ErrClosed is a write handed to a Writer after its Close.
var ErrClosed = errors.New("write: the writer is closed")

// DefaultMaxBatch is the most writes one transaction takes where Options does
// not say.
const DefaultMaxBatch = 256

// Options sets how a Writer batches. The zero value is ready to use.
type Options struct {
	// MaxBatch is the most writes one transaction takes. Zero or less is
	// DefaultMaxBatch.
	MaxBatch int
}

// A Writer is the one writer of a database: every write goes through its Do.
// It is safe for use by many goroutines.
type Writer struct {
	db    *sql.DB
	ctx   context.Context // the transactions' context: no caller's, so one caller's end ends no one else's write
	batch int
	in    chan job
	done  chan struct{}
	// mu holds Close out while a write is being queued: a closed queue is
	// never sent to.
	mu     sync.RWMutex
	closed bool
}

// A txFunc is one write, made inside the transaction it is handed.
type txFunc func(ctx context.Context, tx *sql.Tx) error

// A job is one write waiting in a Writer's queue, and where its error goes.
type job struct {
	fn  txFunc
	err chan error
}

// New starts the one writer of db. The caller keeps db: Close of the Writer
// does not close it. A Writer that is not closed keeps its goroutine.
func New(db *sql.DB, opts Options) *Writer {
	w := newWriter(db, opts)
	go w.run()
	return w
}

// newWriter is a Writer on db whose goroutine is not started yet. Its queue
// holds at least DefaultMaxBatch writes, so a small batch does not make
// callers wait to queue.
func newWriter(db *sql.DB, opts Options) *Writer {
	n := opts.MaxBatch
	if n <= 0 {
		n = DefaultMaxBatch
	}
	return &Writer{
		db:    db,
		ctx:   context.Background(), //nolint:forbidigo // go.concurrency.1: the transactions are no caller's, and New takes no context
		batch: n,
		in:    make(chan job, max(n, DefaultMaxBatch)),
		done:  make(chan struct{}),
	}
}

// Do queues fn and waits for the transaction that makes it. It returns nil once
// that transaction has committed, and otherwise the error of fn or of the
// transaction. The context fn is handed is the writer's, not ctx.
//
// A ctx that has ended before the write is queued queues nothing. When ctx ends
// while Do waits, Do returns ctx's error, and a write already queued is still
// committed with the rest. After Close, Do returns ErrClosed.
func (w *Writer) Do(ctx context.Context, fn func(ctx context.Context, tx *sql.Tx) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	j := job{fn: fn, err: make(chan error, 1)}
	if err := w.queue(ctx, j); err != nil {
		return err
	}
	select {
	case err := <-j.err:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// queue hands j to the writer's goroutine, unless the Writer is closed or ctx
// ends first.
func (w *Writer) queue(ctx context.Context, j job) error {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.closed {
		return ErrClosed
	}
	select {
	case w.in <- j:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close commits what is queued and stops the writer. It returns when that is
// done, also where another Close was first. It does not close the database. The
// error of each write goes to its Do, so Close returns nil.
func (w *Writer) Close() error {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		close(w.in)
	}
	w.mu.Unlock()
	<-w.done
	return nil
}

// run commits what the queue holds until it is closed and empty.
func (w *Writer) run() {
	defer close(w.done)
	for j := range w.in {
		batch := []job{j}
	more:
		for len(batch) < w.batch {
			select {
			case j, ok := <-w.in:
				if !ok {
					break more
				}
				batch = append(batch, j)
			default:
				break more
			}
		}
		fns := make([]txFunc, len(batch))
		for i, j := range batch {
			fns[i] = j.fn
		}
		for i, err := range w.commit(fns) {
			batch[i].err <- err
		}
	}
}
