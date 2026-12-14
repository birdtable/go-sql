-- authors.a_book_each
SELECT a.* FROM authors AS a WHERE NOT EXISTS (SELECT 1 FROM books AS b WHERE b.author_id = a.id);
-- loans.not_its_own
SELECT l.* FROM loans AS l WHERE l.previous = l.id;
-- loans.one_after_each
SELECT l.* FROM loans AS l WHERE (SELECT count(*) FROM loans AS n WHERE n.previous = l.id) > 1;
