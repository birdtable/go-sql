package write_test

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/birdtable/go-sql/write"
	_ "modernc.org/sqlite"
)

func Example() {
	dir, err := os.MkdirTemp("", "myprogram")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(dir)
	db, err := sql.Open("sqlite", filepath.Join(dir, "events.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `CREATE TABLE events (name TEXT)`); err != nil {
		log.Fatal(err)
	}

	w := write.New(db, write.Options{}) // one writer for the database, shared by every goroutine
	var wg sync.WaitGroup
	for _, name := range []string{"start", "save", "stop"} {
		wg.Go(func() {
			err := w.Do(ctx, func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `INSERT INTO events (name) VALUES (?)`, name)
				return err
			})
			if err != nil {
				log.Print(err)
			}
		})
	}
	wg.Wait() // each Do has returned, so its row has committed
	if err := w.Close(); err != nil {
		log.Fatal(err)
	}

	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM events`).Scan(&n); err != nil {
		log.Fatal(err)
	}
	fmt.Println(n, "events")
	// Output: 3 events
}
