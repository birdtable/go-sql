package load_test

import "testing"

// SQLite undoes a refused statement alone, every row of it, and the
// transaction goes on.
func TestSQLiteGoesOnAfterARefusedInsertOfSeveralRows(t *testing.T) {
	t.Parallel()
	_, tx := sqlite(t, every())
	if _, err := tx.ExecContext(t.Context(), `INSERT INTO "rows" (label) VALUES ('kept')`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(t.Context(), `INSERT INTO "rows" (label) VALUES ('a'), ('kept'), ('b')`); err == nil {
		t.Fatal("SQLite took a label twice in a unique index")
	}
	var count int
	if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM "rows"`).Scan(&count); err != nil || count != 1 {
		t.Errorf("count = %d, %v, want the one row kept before the refusal", count, err)
	}
	if _, err := tx.ExecContext(t.Context(), `INSERT INTO "rows" (label) VALUES ('a')`); err != nil {
		t.Errorf("SQLite refused a row after a refusal: %v", err)
	}
}
