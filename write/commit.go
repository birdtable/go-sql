package write

import (
	"database/sql"
	"errors"
)

// commit makes fns in one transaction, and its answer's i-th error is fns[i]'s:
// every one nil once the transaction commits. When a write fails, the
// transaction is rolled back and each write is made again in a transaction of
// its own, so a write that fails fails alone and leaves nothing behind, and the
// others land.
func (w *Writer) commit(fns []txFunc) []error {
	errs := make([]error, len(fns))
	err := w.inOne(fns)
	if err == nil {
		return errs
	}
	if len(fns) == 1 {
		errs[0] = err
		return errs
	}
	for i, fn := range fns {
		errs[i] = w.inOne([]txFunc{fn})
	}
	return errs
}

// inOne makes fns in one transaction: all of them, or none when one fails.
func (w *Writer) inOne(fns []txFunc) (err error) {
	tx, err := w.db.BeginTx(w.ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if rerr := tx.Rollback(); !errors.Is(rerr, sql.ErrTxDone) {
			err = errors.Join(err, rerr)
		}
	}()
	for _, fn := range fns {
		if err := fn(w.ctx, tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}
