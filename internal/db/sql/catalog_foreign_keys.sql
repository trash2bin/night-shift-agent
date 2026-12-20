SELECT row_to_json(f)::text AS info
FROM (
  SELECT n.nspname AS schema,
         c.relname AS "table",
         c.oid::text AS oid,
         con.confdeltype::text AS del,
         con.confupdtype::text AS upd,
         (SELECT json_agg(a.attname ORDER BY u.ord)
          FROM unnest(con.conkey) WITH ORDINALITY u(attnum, ord)
          JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = u.attnum) AS child_cols,
         (SELECT json_agg(a.attname ORDER BY u.ord)
          FROM unnest(con.confkey) WITH ORDINALITY u(attnum, ord)
          JOIN pg_attribute a ON a.attrelid = con.confrelid AND a.attnum = u.attnum) AS parent_cols
  FROM pg_constraint con
  JOIN pg_class c ON c.oid = con.conrelid
  JOIN pg_namespace n ON n.oid = c.relnamespace
  WHERE con.contype = 'f' AND con.confrelid = %s::oid
  ORDER BY con.conname
) f
