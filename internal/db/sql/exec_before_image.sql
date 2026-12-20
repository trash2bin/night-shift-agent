SELECT row_to_json(q)::text
FROM (
  SELECT * FROM %s WHERE %s FOR UPDATE
) q
;
