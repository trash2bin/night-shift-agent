// psql.go: постоянное правило forbidden-psql и подсказка использовать тулы db_* и sql_exec.
package gate

const psqlHint = "use db_connect/db_query; change data via an sql_exec plan action"

func (e *Engine) checkPSQL(base string) (Result, bool) {
	if base != "psql" {
		return Result{}, false
	}
	return Result{Class: Forbidden, Rule: "forbidden-psql", Cause: psqlHint}, true
}
