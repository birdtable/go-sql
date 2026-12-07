// Package write is the one writer of a database, over database/sql: every
// write is a function of a transaction, and one goroutine makes them all, in
// small transactions (group commit). A write waits in the queue while the
// transaction before it commits, and the next transaction takes every write
// then waiting, so writers at once share one commit and none waits on a timer.
// Reads go to the database directly and see what has committed. The package
// imports no driver: the program opens the database with the one it chooses.
//
// It promises, on Linux, macOS and Windows:
//
//   - A transaction holds at most Options.MaxBatch writes, and at most
//     DefaultMaxBatch, 256, where that is zero or less.
//   - A failed batch is rolled back and each of its writes is retried in a
//     transaction of its own, so a write that fails fails alone, leaves nothing
//     behind, and the others land.
//   - Close commits what is queued, and a write after it is refused with
//     ErrClosed.
//   - One caller's context never cancels another's write. A caller that stops
//     waiting does not take its write back: one already queued is committed
//     with the rest.
//
// Because of the retry, the function of a write may run more than once. Only
// what it did in the transaction that committed is kept, so whatever it does
// outside the transaction must be safe to do again. It may also run after its
// Do has returned, when the caller stopped waiting.
//
// The writer takes a Commit that returns an error to have committed nothing. A
// database reached over a network can commit and then lose the reply: a batch
// of two or more is then made again and lands twice, and a write alone in its
// transaction is reported failed although it landed. On such a database, make
// each write safe to repeat.
//
// The function runs on the writer's goroutine. It must not call Do or Close of
// the same Writer, which would wait on itself, and it must not commit or roll
// back the transaction it is handed. A panic in it is on that goroutine, where
// no caller's recover reaches it, so it ends the program.
package write
