-- books(author_id) -> authors(id)
SELECT count(*) FROM "books" AS c WHERE c."author_id" IS NOT NULL AND NOT EXISTS (SELECT 1 FROM "authors" AS p WHERE p."id" = c."author_id");
-- loans(isbn) -> books(isbn)
SELECT count(*) FROM "loans" AS c WHERE c."isbn" IS NOT NULL AND NOT EXISTS (SELECT 1 FROM "books" AS p WHERE p."isbn" = c."isbn");
-- loans(previous) -> loans(id)
SELECT count(*) FROM "loans" AS c WHERE c."previous" IS NOT NULL AND NOT EXISTS (SELECT 1 FROM "loans" AS p WHERE p."id" = c."previous");
