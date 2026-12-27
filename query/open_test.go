package query

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
)

// What it costs when this fails: an open fails at random, by the order the
// driver makes a DSN's settings in; one that can never be made is asked for
// without end; or any other refusal is asked for again.
func TestOnlyAnOpenRefusedForTheTempDirectoryIsMadeAgain(t *testing.T) {
	t.Parallel()
	temp := errors.New("could not set invalid or local option for global database config: temp_directory=")
	other := errors.New("could not open database")
	for _, c := range []struct {
		name  string
		fails int
		with  error
		tries int
		want  error
	}{
		{"at once", 0, nil, 1, nil},
		{"after two refusals of temp_directory", 2, temp, 3, nil},
		{"at the last try", openTries - 1, temp, openTries, nil},
		{"never, for temp_directory", openTries + 1, temp, openTries, temp},
		{"never, for another reason", openTries + 1, other, 1, other},
	} {
		tries := 0
		db, err := openDB(func() (*sql.DB, error) {
			if tries++; tries <= c.fails {
				return nil, c.with
			}
			return sql.OpenDB(&engine{}), nil
		})
		if !errors.Is(err, c.want) || (db == nil) != (c.want != nil) || tries != c.tries {
			t.Errorf("opens %s: %v after %d tries, want %v after %d", c.name, err, tries, c.want, c.tries)
		}
		if db != nil {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		}
	}
}

// What it costs when this fails: DuckDB is asked to spill nowhere after its
// external access is off, which it refuses, more often than openDB tries.
func TestTheTempDirectoryIsSetJustBeforeExternalAccess(t *testing.T) {
	t.Parallel()
	for _, s := range []string{openSettings, parseSettings} {
		if !strings.Contains(s, "&temp_directory=&enable_external_access=false") {
			t.Errorf("the settings %s do not hold them side by side", s)
		}
	}
}

// What it costs when this fails: a database that can spill to disk, or one
// whose DuckDB no longer has the setting, passes as locked down, since the
// value wanted is the empty one a missing setting gives too.
func TestAnEmptySettingMustReadBackPresentAndEmpty(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		temp []driver.Value
		want error
	}{
		{"empty", []driver.Value{"temp_directory", ""}, nil},
		{"a folder", []driver.Value{"temp_directory", ".tmp"}, ErrLockdown},
		{"NULL", []driver.Value{"temp_directory", nil}, ErrLockdown},
		{"missing", nil, ErrLockdown},
	} {
		e := &engine{settings: [][]driver.Value{
			{"access_mode", "read_only"}, {"allow_unsigned_extensions", "false"}, {"lock_configuration", "true"}, {"threads", "1"},
		}}
		for _, s := range lockdown() {
			e.settings = append(e.settings, []driver.Value{s.name, s.want})
		}
		if c.temp != nil {
			e.settings = append(e.settings, c.temp)
		}
		db := sql.OpenDB(e)
		conn, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		r := &Runner{db: db, conn: conn, limits: Limits{Threads: 1}}
		if err := r.checkLockdown(t.Context()); !errors.Is(err, c.want) {
			t.Errorf("temp_directory %s: %v, want %v", c.name, err, c.want)
		}
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}
}
