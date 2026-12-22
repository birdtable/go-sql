package duckdbtest

import "testing"

// DuckDB takes nothing more in a transaction once it refuses a statement,
// and has no SAVEPOINT to go back to, so the line of a row refused among
// several cannot be looked for in the caller's transaction.
func TestDuckDBTakesNothingAfterARefusedInsertOfSeveralRows(t *testing.T) {
	t.Parallel()
	_, tx := open(t)
	if _, err := tx.ExecContext(t.Context(), `INSERT INTO rows (label) VALUES ('kept')`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(t.Context(), `INSERT INTO rows (label) VALUES ('a'), ('kept'), ('b')`); err == nil {
		t.Fatal("DuckDB took a label twice in a unique index")
	}
	for _, q := range []string{`SELECT 1`, `INSERT INTO rows (label) VALUES ('c')`, `SAVEPOINT s`} {
		if _, err := tx.ExecContext(t.Context(), q); err == nil {
			t.Errorf("DuckDB took %s after a refusal, want it refused until the rollback", q)
		}
	}
	_, fresh := open(t)
	if _, err := fresh.ExecContext(t.Context(), `SAVEPOINT s`); err == nil {
		t.Error("DuckDB took SAVEPOINT, which it had not: a refused row's line can now be looked for")
	}
}
