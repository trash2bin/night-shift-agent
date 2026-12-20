SELECT c.oid::text AS oid, n.nspname AS schema, c.relname AS name
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relname = %s
  AND c.relkind IN ('r', 'p')
  AND pg_table_is_visible(c.oid)
LIMIT 1
