// queries.go: встроенные SQL-шаблоны и их чтение из internal/db/sql.
package db

import (
	"embed"
	"fmt"
)

//go:embed sql/*.sql
var queryFS embed.FS

func queryText(name string, args ...any) string {
	data, err := queryFS.ReadFile("sql/" + name + ".sql")
	if err != nil {
		panic("db: missing embedded SQL " + name)
	}
	if len(args) == 0 {
		return string(data)
	}
	return fmt.Sprintf(string(data), args...)
}
