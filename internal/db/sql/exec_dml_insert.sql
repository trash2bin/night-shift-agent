WITH agent_dml AS (%s RETURNING *) SELECT row_to_json(agent_dml)::text FROM agent_dml;
;
