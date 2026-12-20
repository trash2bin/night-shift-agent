WITH agent_dml AS (%s RETURNING %s) SELECT row_to_json(agent_dml)::text FROM agent_dml;
;
