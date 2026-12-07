CREATE TABLE IF NOT EXISTS authors (
  id INTEGER NOT NULL,
  name TEXT NOT NULL,
  active INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0, 1)),
  PRIMARY KEY (id)
) STRICT;
CREATE TABLE IF NOT EXISTS books (
  author_id INTEGER NOT NULL,
  isbn TEXT NOT NULL CHECK (isbn GLOB '[0-9]*'),
  "order" INTEGER NOT NULL DEFAULT 0 CHECK ("order" >= 0),
  at INTEGER NOT NULL CHECK (at >= 0),
  reading INTEGER CHECK (reading > 0),
  cover BLOB CHECK (cover IS NULL OR length(cover) <= 8),
  price REAL,
  weight REAL,
  tags TEXT,
  extra TEXT,
  PRIMARY KEY (author_id, isbn),
  FOREIGN KEY (author_id) REFERENCES authors (id) DEFERRABLE INITIALLY DEFERRED
) STRICT, WITHOUT ROWID;
CREATE UNIQUE INDEX IF NOT EXISTS books_isbn ON books (isbn);
CREATE INDEX IF NOT EXISTS books_order_at ON books ("order", at);
CREATE TABLE IF NOT EXISTS loans (
  id TEXT NOT NULL,
  isbn TEXT NOT NULL,
  previous TEXT,
  PRIMARY KEY (id),
  FOREIGN KEY (isbn) REFERENCES books (isbn) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY (previous) REFERENCES loans (id) DEFERRABLE INITIALLY DEFERRED
) STRICT;
