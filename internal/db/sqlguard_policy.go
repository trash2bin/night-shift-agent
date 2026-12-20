// sqlguard_policy.go: закрытые allowlist-таблицы SQL guard.
// Списки намеренно зашиты в код и не являются конфигом: их нельзя ослабить
// policy/override, а имена узлов и операторов связаны с protobuf-схемой pg_query_go.
package db

var (
	readAllowedNodes = map[string]bool{
		"select_stmt":       true,
		"range_var":         true,
		"res_target":        true,
		"column_ref":        true,
		"a_star":            true,
		"a_const":           true,
		"string":            true,
		"integer":           true,
		"float":             true,
		"boolean":           true,
		"func_call":         true,
		"a_expr":            true,
		"bool_expr":         true,
		"boolean_test":      true,
		"null_test":         true,
		"sqlvalue_function": true,
		"type_cast":         true,
		"case_expr":         true,
		"case_when":         true,
		"coalesce_expr":     true,
		"nullif_expr":       true,
		"min_max_expr":      true,
		"list":              true,
		"sort_by":           true,
		"join_expr":         true,
		"alias":             true,
	}
	writeAllowedNodes = map[string]bool{
		"a_const":       true,
		"string":        true,
		"integer":       true,
		"float":         true,
		"boolean":       true,
		"column_ref":    true,
		"a_expr":        true,
		"bool_expr":     true,
		"boolean_test":  true,
		"null_test":     true,
		"type_cast":     true,
		"case_expr":     true,
		"case_when":     true,
		"coalesce_expr": true,
		"nullif_expr":   true,
		"min_max_expr":  true,
		"list":          true,
	}
	deniedRelations = map[string]bool{
		"pg_authid":        true,
		"pg_shadow":        true,
		"pg_user_mappings": true,
		"pg_largeobject":   true,
		"pg_toast":         true,
	}
	allowedCatalogRelations = map[string]bool{
		"pg_database":         true,
		"pg_class":            true,
		"pg_namespace":        true,
		"pg_attribute":        true,
		"pg_constraint":       true,
		"pg_index":            true,
		"pg_trigger":          true,
		"pg_type":             true,
		"pg_settings":         true,
		"pg_tables":           true,
		"pg_views":            true,
		"pg_stat_user_tables": true,
	}
	deniedReadFunctions = map[string]bool{
		"pg_read_file":                 true,
		"pg_read_binary_file":          true,
		"pg_ls_dir":                    true,
		"lo_import":                    true,
		"lo_export":                    true,
		"nextval":                      true,
		"setval":                       true,
		"set_config":                   true,
		"pg_terminate_backend":         true,
		"pg_cancel_backend":            true,
		"pg_reload_conf":               true,
		"pg_rotate_logfile":            true,
		"pg_sleep":                     true,
		"query_to_xml":                 true,
		"dblink":                       true,
		"dblink_exec":                  true,
		"dblink_connect":               true,
		"dblink_create_foreign_server": true,
	}
	allowedFunctions = map[string]bool{
		"count": true, "sum": true, "avg": true, "min": true, "max": true,
		"string_agg": true, "array_agg": true, "json_agg": true, "jsonb_agg": true,
		"coalesce": true, "nullif": true, "greatest": true, "least": true,
		"lower": true, "upper": true, "length": true, "trim": true, "btrim": true,
		"abs": true, "round": true, "date_trunc": true, "to_char": true,
		"current_database": true, "current_user": true, "session_user": true,
		"version": true, "now": true,
		// parser helpers for LIKE ... ESCAPE and SIMILAR TO
		"like_escape": true, "similar_to_escape": true,
	}
	allowedOperators = map[string]bool{
		"=": true, "<>": true, "<": true, "<=": true, ">": true, ">=": true,
		"+": true, "-": true, "*": true, "/": true, "%": true, "^": true,
		"||": true, "~": true, "!~": true, "~*": true, "!~*": true,
	}
	allowedTypes = map[string]bool{
		"bool": true, "int2": true, "int4": true, "int8": true,
		"numeric": true, "float4": true, "float8": true,
		"text": true, "varchar": true, "bpchar": true, "char": true,
		"date": true, "time": true, "timetz": true, "timestamp": true,
		"timestamptz": true, "interval": true,
	}
	systemSchemas = map[string]bool{
		"pg_catalog": true, "information_schema": true, "pg_toast": true,
	}
)
