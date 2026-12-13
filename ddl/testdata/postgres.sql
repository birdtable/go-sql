CREATE TABLE IF NOT EXISTS authors (
  id BIGINT GENERATED ALWAYS AS IDENTITY NOT NULL,
  name TEXT NOT NULL,
  active BIGINT NOT NULL DEFAULT 1 CHECK (active IN (0, 1)),
  PRIMARY KEY (id)
);
COMMENT ON TABLE authors IS E'Who writes the books: one row a person, "a\\b" and ''c'' kept as written.';
COMMENT ON COLUMN authors.name IS E'The name on the cover.';
CREATE TABLE IF NOT EXISTS books (
  author_id BIGINT NOT NULL,
  isbn TEXT NOT NULL CHECK (isbn ~ '^[0-9].*$'),
  "order" BIGINT NOT NULL DEFAULT 0 CHECK ("order" >= 0),
  at BIGINT NOT NULL CHECK (at >= 0),
  reading BIGINT CHECK (reading > 0),
  cover BYTEA CHECK (cover IS NULL OR length(cover) <= 8),
  price DOUBLE PRECISION,
  weight DOUBLE PRECISION,
  tags TEXT,
  extra TEXT,
  PRIMARY KEY (author_id, isbn)
);
COMMENT ON COLUMN books."order" IS E'Where the book stands on its shelf.';
CREATE UNIQUE INDEX IF NOT EXISTS books_isbn ON books (isbn);
CREATE INDEX IF NOT EXISTS books_order_at ON books ("order", at);
CREATE TABLE IF NOT EXISTS loans (
  id TEXT NOT NULL,
  isbn TEXT NOT NULL,
  previous TEXT,
  PRIMARY KEY (id)
);
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'books_author_id_fkey' AND conrelid = 'books'::regclass) THEN
    ALTER TABLE books ADD CONSTRAINT books_author_id_fkey FOREIGN KEY (author_id) REFERENCES authors (id) DEFERRABLE INITIALLY DEFERRED;
  END IF;
END $$;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'loans_isbn_fkey' AND conrelid = 'loans'::regclass) THEN
    ALTER TABLE loans ADD CONSTRAINT loans_isbn_fkey FOREIGN KEY (isbn) REFERENCES books (isbn) DEFERRABLE INITIALLY DEFERRED;
  END IF;
END $$;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'loans_previous_fkey' AND conrelid = 'loans'::regclass) THEN
    ALTER TABLE loans ADD CONSTRAINT loans_previous_fkey FOREIGN KEY (previous) REFERENCES loans (id) DEFERRABLE INITIALLY DEFERRED;
  END IF;
END $$;
