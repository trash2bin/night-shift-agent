SELECT a.attname AS name
FROM pg_index i
JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY(i.indkey)
WHERE i.indrelid = %s::oid AND i.indisprimary
ORDER BY array_position(i.indkey, a.attnum)
