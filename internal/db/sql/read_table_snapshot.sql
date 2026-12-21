SELECT json_build_object(
  'rows', (SELECT count(*) FROM %s),
  'items', COALESCE((
    SELECT json_agg(row_to_json(q))
    FROM (SELECT * FROM %s ORDER BY %s LIMIT %d) q
  ), '[]'::json)
)::text;
