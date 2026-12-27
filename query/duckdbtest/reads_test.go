package duckdbtest

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/go-sql/query"
)

// A write is one a WITH may hold on table t, and the kind DuckDB gives it in
// a parse, or "" where DuckDB's own parser refuses it there.
type write struct{ verb, sql, kind string }

func writes(out string) []write {
	return []write{
		{"INSERT", `INSERT INTO t VALUES (9, 'nine') RETURNING n`, "INSERT_QUERY_NODE"},
		{"UPDATE", `UPDATE t SET n = 9 RETURNING n`, "UPDATE_QUERY_NODE"},
		{"DELETE", `DELETE FROM t RETURNING n`, "DELETE_QUERY_NODE"},
		{"TRUNCATE", `TRUNCATE t`, "DELETE_QUERY_NODE"},
		{"COPY", `COPY t TO '` + out + `'`, "COPY_QUERY_NODE"},
		// "A CTE body must be a SELECT, INSERT, UPDATE, DELETE, or COPY TO
		// statement": should a new DuckDB take it, this row goes red.
		{"MERGE", `MERGE INTO t USING (SELECT 1 AS n) s ON t.n = s.n WHEN MATCHED THEN DELETE RETURNING n`, ""},
	}
}

// placed is a query for each place a WITH may hold body.
func placed(body string) map[string]string {
	d := `WITH d AS (` + body + `) SELECT `
	return map[string]string{
		"at the top":                   d + `* FROM d`,
		"in a FROM subquery":           `SELECT * FROM (` + d + `* FROM d) s`,
		"in a scalar subquery":         `SELECT (` + d + `count(*) FROM d)`,
		"in another WITH":              `WITH o AS (` + d + `* FROM d) SELECT * FROM o`,
		"in a side of a UNION":         `SELECT 1 UNION ALL (` + d + `1 FROM d)`,
		"under names that spell kinds": `WITH "SELECT_NODE" AS (` + body + `) SELECT 'SELECT_NODE' AS "type" FROM "SELECT_NODE"`,
	}
}

// What it costs when this fails: a query handed over as a SELECT writes from
// inside a WITH, for a caller that vets it with OneSelect and runs it where
// it may write; or Run leaves the refusal to the read-only file alone.
func TestAWriteInsideAWITHIsRefusedAtAnyDepth(t *testing.T) {
	t.Parallel()
	path := fixture(t)
	before := sum(t, path)
	out := filepath.Join(filepath.Dir(path), "out.csv")
	r := open(t, path, limits())
	for _, w := range writes(out) {
		for place, q := range placed(w.sql) {
			_, errRun := r.Run(t.Context(), q)
			for by, err := range map[string]error{"Run": errRun, "OneSelect": query.OneSelect(t.Context(), q)} {
				if !errors.Is(err, query.ErrNotOneSelect) {
					t.Errorf("%s %s: %s gives %v, want ErrNotOneSelect", w.verb, place, by, err)
					continue
				}
				if w.kind == "" && err.Error() != query.ErrNotOneSelect.Error() {
					t.Errorf("%s %s: %s gives %v, want DuckDB's parser to refuse it", w.verb, place, by, err)
				}
				if !strings.Contains(err.Error(), w.kind) {
					t.Errorf("%s %s: %s gives %v, want it to name %s", w.verb, place, by, err, w.kind)
				}
			}
		}
	}
	if got := one(t, r, `SELECT sum(n) FROM t`); fmt.Sprint(got) != "10" {
		t.Errorf("t's numbers add up to %v, want 10", got)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("COPY made %s: %v", out, err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if sum(t, path) != before {
		t.Error("the database file changed")
	}
}

// What it costs when this fails: DuckDB stores a view or a macro that writes
// from inside a WITH, and Open takes the file that holds it. The pinned
// DuckDB stores none; what Open does with a parse of one is held without
// DuckDB, by query's own tests.
func TestNoFileOpensWithAStoredWriteInsideAWITH(t *testing.T) {
	t.Parallel()
	for _, w := range writes("out.csv") {
		for place, q := range placed(w.sql) {
			for _, create := range []string{`CREATE VIEW v AS ` + q, `CREATE MACRO m() AS TABLE ` + q, `CREATE MACRO m() AS (` + q + `)`} {
				path := fixture(t)
				db, err := sql.Open("duckdb", path)
				if err != nil {
					t.Fatal(err)
				}
				_, errStore := db.ExecContext(t.Context(), create)
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
				if errStore != nil {
					// DuckDB's binder: "not allowed as CTE bodies inside a
					// VIEW" or "WITH clause containing a data-modifying
					// statement must be at the top level". Its parser: "A
					// CTE body must be ...".
					if s := errStore.Error(); !strings.Contains(s, "CTE bod") && !strings.Contains(s, "WITH clause") {
						t.Errorf("%s %s: DuckDB refuses %s for another reason: %v", w.verb, place, create, errStore)
					}
					continue
				}
				r, err := query.Open(t.Context(), path, limits())
				if !errors.Is(err, query.ErrNotOneSelect) {
					t.Errorf("%s %s: DuckDB stores %s, and Open gives %v, want ErrNotOneSelect", w.verb, place, create, err)
				}
				if err == nil {
					if err := r.Close(); err != nil {
						t.Error(err)
					}
				}
			}
		}
	}
}

// reading is a query of each form that only reads.
func reading() []string {
	return []string{
		`SELECT n FROM t`,
		`SELECT 1 UNION ALL SELECT 2`,
		`SELECT 1 EXCEPT SELECT 2`,
		`SELECT 1 INTERSECT SELECT 1`,
		`WITH c AS (SELECT 1 AS n) SELECT n FROM c`,
		`WITH c AS MATERIALIZED (SELECT 1 AS n) SELECT n FROM c`,
		`WITH c AS (SELECT 1 UNION SELECT 2) SELECT * FROM c`,
		`WITH RECURSIVE c AS (SELECT 1 AS n UNION ALL SELECT n + 1 FROM c WHERE n < 3) SELECT n FROM c`,
		`WITH RECURSIVE c(a, b) USING KEY (a) AS (SELECT 1, 2 UNION SELECT a, b + 1 FROM c WHERE b < 3) SELECT * FROM c`,
		`VALUES (1), (2)`,
		`WITH c(n) AS (VALUES (1), (2)) SELECT n FROM c`,
		`SELECT * FROM (VALUES (1), (2)) v(n)`,
		`FROM t SELECT n`,
		`FROM t`,
		`TABLE t`,
		`PIVOT t ON label IN ('row 1', 'row 2') USING sum(n)`,
		`SELECT * FROM t PIVOT (sum(n) FOR label IN ('row 1', 'row 2'))`,
		`UNPIVOT t ON n INTO NAME k VALUE v`,
		`DESCRIBE t`,
		`SELECT * FROM (DESCRIBE t)`,
		`SHOW TABLES`,
		`SUMMARIZE t`,
		`SELECT * FROM (SELECT 1) s`,
		`SELECT (SELECT 1)`,
		`SELECT n FROM t WHERE n IN (SELECT 1)`,
		`SELECT n FROM t WHERE EXISTS (SELECT 1)`,
		`SELECT n FROM t WHERE n > ANY (SELECT 1)`,
		`SELECT ARRAY(SELECT 1)`,
		`SELECT n FROM t ORDER BY (SELECT 1) LIMIT (SELECT 1)`,
		`SELECT count(*) FROM t GROUP BY n HAVING n > (SELECT 1)`,
		`SELECT n FROM t QUALIFY row_number() OVER (ORDER BY n) > (SELECT 1)`,
		`SELECT * FROM t JOIN LATERAL (SELECT t.n) s ON true`,
		`SELECT a.n FROM t a ASOF JOIN t b ON a.n >= b.n`,
		`SELECT a.n FROM t a POSITIONAL JOIN t b`,
		`SELECT list_transform((SELECT [1]), lambda x: x + 1)`,
		`SELECT CASE WHEN n > 1 THEN (SELECT 1) ELSE (SELECT 2) END FROM t TABLESAMPLE 10%`,
		// Names, aliases, fields and constants that spell a writing kind or
		// a key of the parse.
		`WITH "INSERT_QUERY_NODE" AS (SELECT 'DELETE_QUERY_NODE' AS "type") SELECT "type" AS "node" FROM "INSERT_QUERY_NODE" AS "cte_map"`,
		`SELECT {'type': 'DELETE_QUERY_NODE', 'cte_map': 1, 'node': 2, 'query_node': 3} AS "query_node"`,
		`SELECT CAST({'node': 1, 'cte_map': 2} AS STRUCT(node INTEGER, cte_map INTEGER))`,
		`SELECT * REPLACE (1 AS "cte_map") FROM (SELECT 2 AS "cte_map", 3 AS "node")`,
		`SELECT struct_pack("node" := 1, "query_node" := 'UPDATE_QUERY_NODE', "cte_map" := 2)`,
	}
}

// What it costs when this fails: a query that only reads is refused, for its
// form or for a name in it.
func TestEveryFormThatOnlyReadsIsTaken(t *testing.T) {
	t.Parallel()
	r := open(t, fixture(t), limits())
	for _, q := range reading() {
		if _, err := r.Run(t.Context(), q); err != nil {
			t.Errorf("%s: Run gives %v, want its answer", q, err)
		}
		if err := query.OneSelect(t.Context(), q); err != nil {
			t.Errorf("%s: OneSelect gives %v, want it taken", q, err)
		}
	}
}
