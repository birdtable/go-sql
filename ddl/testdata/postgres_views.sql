CREATE TEMP VIEW made_object AS SELECT json_build_object('name', "t"."name", 'order', "t"."order", 'gone', "t"."gone") AS o
  FROM (SELECT 'a "b"'::text AS name, 7 AS "order", NULL::text AS gone) AS t;
CREATE TEMP VIEW made_times AS SELECT to_timestamp("t"."a" / 1000.0) AS later, to_timestamp("t"."b" / 1000.0) AS earlier, "t"."a" AS ms
  FROM (SELECT 1234::bigint AS a, -1::bigint AS b) AS t;
CREATE TEMP VIEW made_keys AS SELECT (("doc"::jsonb)->>'name') AS name, CAST(("doc"::jsonb)->>'n' AS BIGINT) AS n, (CASE ("doc"::jsonb)->'on' WHEN 'true'::jsonb THEN 1 WHEN 'false'::jsonb THEN 0 END) AS flag, (("doc"::jsonb)->>'gone') AS gone
  FROM (SELECT '{"name":"a","n":"7","on":false}'::text AS doc) AS t;
DO $$ BEGIN
  ASSERT (SELECT o::jsonb = '{"name": "a \"b\"", "order": 7, "gone": null}'::jsonb FROM made_object), 'the object';
  ASSERT (SELECT later = TIMESTAMPTZ '1970-01-01 00:00:01.234+00' FROM made_times), 'milliseconds';
  ASSERT (SELECT earlier = TIMESTAMPTZ '1969-12-31 23:59:59.999+00' FROM made_times), 'before 1970';
  ASSERT (SELECT ms = 1234 FROM made_times), 'a time as its milliseconds';
  ASSERT (SELECT name = 'a' AND n = 7 AND flag = 0 AND gone IS NULL FROM made_keys), 'the keys';
END $$;
