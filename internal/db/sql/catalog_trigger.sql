SELECT tgname AS name
FROM pg_trigger
WHERE tgrelid = %s::oid AND NOT tgisinternal
LIMIT 1
