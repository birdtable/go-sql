CREATE SEQUENCE IF NOT EXISTS authors_id_seq;
CREATE TABLE IF NOT EXISTS authors (
  id BIGINT DEFAULT nextval('authors_id_seq') NOT NULL,
  name VARCHAR NOT NULL,
  active BOOLEAN DEFAULT true NOT NULL,
  PRIMARY KEY (id)
);
COMMENT ON TABLE authors IS 'Who writes the books: one row a person, "a\b" and ''c'' kept as written.';
COMMENT ON COLUMN authors.name IS 'The name on the cover.';
CREATE TABLE IF NOT EXISTS books (
  author_id BIGINT NOT NULL,
  isbn VARCHAR NOT NULL CHECK (isbn GLOB '[0-9]*'),
  "order" BIGINT DEFAULT 0 NOT NULL CHECK ("order" >= 0),
  "at" TIMESTAMPTZ NOT NULL CHECK (epoch_ms("at") >= 0),
  reading INTERVAL CHECK (epoch_ms(reading) > 0),
  cover BLOB CHECK (cover IS NULL OR octet_length(cover) <= 8),
  price DECIMAL(18, 9),
  weight DOUBLE,
  tags VARCHAR[],
  extra JSON,
  PRIMARY KEY (author_id, isbn)
);
COMMENT ON COLUMN books."order" IS 'Where the book stands on its shelf.';
CREATE UNIQUE INDEX IF NOT EXISTS books_isbn ON books (isbn);
CREATE INDEX IF NOT EXISTS books_order_at ON books ("order", "at");
CREATE TABLE IF NOT EXISTS loans (
  id VARCHAR NOT NULL,
  isbn VARCHAR NOT NULL,
  previous VARCHAR,
  PRIMARY KEY (id)
);
