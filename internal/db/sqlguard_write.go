// sqlguard_write.go: проверка однотабличных INSERT VALUES, UPDATE ... WHERE и DELETE ... WHERE.
package db

import (
	"strings"

	pg_query "github.com/pganalyze/pg_query_go/v6"
	"google.golang.org/protobuf/reflect/protoreflect"
)

var arithmeticOperators = map[string]bool{
	"+": true, "-": true, "*": true, "/": true, "%": true, "^": true,
}

// Проверяет однотабличный DML, деплексирует его и возвращает метаданные.
func CheckWrite(raw string) (WriteInfo, error) {
	info, err := parseAndValidateWrite(raw)
	if err != nil {
		return WriteInfo{}, err
	}
	tree, err := pg_query.Parse(raw)
	if err != nil {
		return WriteInfo{}, &GuardError{Kind: "parse", Detail: firstLine(err.Error())}
	}
	canonical, err := pg_query.Deparse(tree)
	if err != nil {
		return WriteInfo{}, &GuardError{Kind: "parse", Detail: "canonical form: " + firstLine(err.Error())}
	}
	canonical = trimStatement(canonical)
	if _, err := parseAndValidateWrite(canonical); err != nil {
		return WriteInfo{}, err
	}
	info.Canonical = canonical
	return info, nil
}

func trimStatement(sql string) string {
	sql = strings.TrimSpace(sql)
	sql = strings.TrimSuffix(sql, ";")
	return strings.TrimSpace(sql)
}

func parseAndValidateWrite(raw string) (WriteInfo, error) {
	tree, err := pg_query.Parse(raw)
	if err != nil {
		return WriteInfo{}, &GuardError{Kind: "parse", Detail: firstLine(err.Error())}
	}
	if len(tree.Stmts) == 0 {
		return WriteInfo{}, &GuardError{Kind: "parse", Detail: "empty query"}
	}
	if len(tree.Stmts) != 1 {
		return WriteInfo{}, &GuardError{Kind: "write", Detail: "one statement is allowed"}
	}
	stmt := tree.Stmts[0].Stmt
	switch {
	case stmt.GetInsertStmt() != nil:
		return validateInsert(stmt.GetInsertStmt())
	case stmt.GetUpdateStmt() != nil:
		return validateUpdate(stmt.GetUpdateStmt())
	case stmt.GetDeleteStmt() != nil:
		return validateDelete(stmt.GetDeleteStmt())
	default:
		return WriteInfo{}, &GuardError{Kind: "write", Detail: nodeName(stmt)}
	}
}

func checkWriteRelation(rv *pg_query.RangeVar) (string, string, error) {
	if rv == nil || rv.Relname == "" {
		return "", "", &GuardError{Kind: "write", Detail: "table is required"}
	}
	if rv.Catalogname != "" {
		return "", "", &GuardError{Kind: "write", Detail: "catalog is not allowed"}
	}
	if rv.Alias != nil && rv.Alias.Aliasname != "" {
		return "", "", &GuardError{Kind: "write", Detail: "table alias is not allowed"}
	}
	schema := strings.ToLower(rv.Schemaname)
	rel := strings.ToLower(rv.Relname)
	if systemSchemas[schema] || strings.HasPrefix(schema, "pg_toast") {
		return "", "", &GuardError{Kind: "write", Detail: "system schema is not allowed"}
	}
	if schema == "" && (deniedRelations[rel] || strings.HasPrefix(rel, "pg_toast") ||
		strings.HasPrefix(rel, "pg_largeobject")) {
		return "", "", &GuardError{Kind: "write", Detail: "system table is not allowed"}
	}
	if err := ValidateTableName(rv.Relname); err != nil {
		return "", "", err
	}
	if rv.Schemaname != "" {
		if err := ValidateTableName(rv.Schemaname); err != nil {
			return "", "", err
		}
	}
	return rv.Schemaname, rv.Relname, nil
}

// Проверяет простое SQL-имя таблицы или схемы.
func ValidateTableName(name string) error {
	if name == "" || len(name) > 63 || strings.ContainsAny(name, " \t\r\n\x00;\"')") {
		return &GuardError{Kind: "write", Detail: "table name is invalid"}
	}
	return nil
}

func validateInsert(stmt *pg_query.InsertStmt) (WriteInfo, error) {
	if stmt.WithClause != nil {
		return WriteInfo{}, &GuardError{Kind: "write", Detail: "WITH is not allowed"}
	}
	if len(stmt.ReturningList) > 0 {
		return WriteInfo{}, &GuardError{Kind: "write", Detail: "RETURNING is not allowed"}
	}
	if stmt.OnConflictClause != nil {
		return WriteInfo{}, &GuardError{Kind: "write", Detail: "ON CONFLICT is not allowed"}
	}
	if stmt.Override != pg_query.OverridingKind_OVERRIDING_KIND_UNDEFINED &&
		stmt.Override != pg_query.OverridingKind_OVERRIDING_NOT_SET {
		return WriteInfo{}, &GuardError{Kind: "write", Detail: "OVERRIDING is not allowed"}
	}
	schema, table, err := checkWriteRelation(stmt.Relation)
	if err != nil {
		return WriteInfo{}, err
	}
	if len(stmt.Cols) == 0 {
		return WriteInfo{}, &GuardError{Kind: "write", Detail: "INSERT requires a column list"}
	}
	columns := make([]string, 0, len(stmt.Cols))
	seen := map[string]bool{}
	for _, node := range stmt.Cols {
		target := node.GetResTarget()
		if target == nil || target.Name == "" || len(target.Indirection) > 0 || target.Val != nil {
			return WriteInfo{}, &GuardError{Kind: "write", Detail: "INSERT column is invalid"}
		}
		key := strings.ToLower(target.Name)
		if seen[key] {
			return WriteInfo{}, &GuardError{Kind: "write", Detail: "duplicate column " + target.Name}
		}
		seen[key] = true
		columns = append(columns, target.Name)
	}
	if stmt.SelectStmt == nil {
		return WriteInfo{}, &GuardError{Kind: "write", Detail: "INSERT requires VALUES"}
	}
	values := stmt.SelectStmt.GetSelectStmt()
	if values == nil || len(values.ValuesLists) == 0 {
		return WriteInfo{}, &GuardError{Kind: "write", Detail: "INSERT ... SELECT is not allowed"}
	}
	if values.WithClause != nil || len(values.FromClause) > 0 || values.WhereClause != nil ||
		len(values.TargetList) > 0 || values.LimitCount != nil || values.LimitOffset != nil ||
		values.Op != pg_query.SetOperation_SETOP_NONE || len(values.SortClause) > 0 ||
		len(values.GroupClause) > 0 || values.HavingClause != nil || len(values.WindowClause) > 0 ||
		values.IntoClause != nil || len(values.LockingClause) > 0 {
		return WriteInfo{}, &GuardError{Kind: "write", Detail: "INSERT requires simple VALUES"}
	}
	rows := make([]map[string]string, 0, len(values.ValuesLists))
	for _, rowNode := range values.ValuesLists {
		list := rowNode.GetList()
		if list == nil || len(list.Items) != len(columns) {
			return WriteInfo{}, &GuardError{Kind: "write", Detail: "VALUES row does not match columns"}
		}
		row := make(map[string]string, len(columns))
		for i, item := range list.Items {
			if err := checkWriteExpr(item, false, true); err != nil {
				return WriteInfo{}, err
			}
			text, err := deparseExpr(item)
			if err != nil {
				return WriteInfo{}, err
			}
			row[columns[i]] = text
		}
		rows = append(rows, row)
	}
	return WriteInfo{Kind: "insert", Table: table, Schema: schema, Columns: columns, Values: rows}, nil
}

func validateUpdate(stmt *pg_query.UpdateStmt) (WriteInfo, error) {
	if stmt.WithClause != nil {
		return WriteInfo{}, &GuardError{Kind: "write", Detail: "WITH is not allowed"}
	}
	if len(stmt.FromClause) > 0 {
		return WriteInfo{}, &GuardError{Kind: "write", Detail: "UPDATE ... FROM is not allowed"}
	}
	if len(stmt.ReturningList) > 0 {
		return WriteInfo{}, &GuardError{Kind: "write", Detail: "RETURNING is not allowed"}
	}
	schema, table, err := checkWriteRelation(stmt.Relation)
	if err != nil {
		return WriteInfo{}, err
	}
	if len(stmt.TargetList) == 0 {
		return WriteInfo{}, &GuardError{Kind: "write", Detail: "UPDATE requires SET columns"}
	}
	columns := make([]string, 0, len(stmt.TargetList))
	seen := map[string]bool{}
	for _, node := range stmt.TargetList {
		target := node.GetResTarget()
		if target == nil || target.Name == "" || len(target.Indirection) > 0 || target.Val == nil {
			return WriteInfo{}, &GuardError{Kind: "write", Detail: "UPDATE target is invalid"}
		}
		key := strings.ToLower(target.Name)
		if seen[key] {
			return WriteInfo{}, &GuardError{Kind: "write", Detail: "duplicate column " + target.Name}
		}
		seen[key] = true
		if err := checkWriteExpr(target.Val, true, false); err != nil {
			return WriteInfo{}, err
		}
		columns = append(columns, target.Name)
	}
	if stmt.WhereClause == nil {
		return WriteInfo{}, &GuardError{Kind: "write", Detail: "UPDATE requires WHERE"}
	}
	if err := checkWriteExpr(stmt.WhereClause, true, false); err != nil {
		return WriteInfo{}, err
	}
	where, err := deparseWhere(stmt.WhereClause)
	if err != nil {
		return WriteInfo{}, err
	}
	return WriteInfo{Kind: "update", Table: table, Schema: schema, WhereSQL: where, Columns: columns}, nil
}

func validateDelete(stmt *pg_query.DeleteStmt) (WriteInfo, error) {
	if stmt.WithClause != nil {
		return WriteInfo{}, &GuardError{Kind: "write", Detail: "WITH is not allowed"}
	}
	if len(stmt.UsingClause) > 0 {
		return WriteInfo{}, &GuardError{Kind: "write", Detail: "DELETE ... USING is not allowed"}
	}
	if len(stmt.ReturningList) > 0 {
		return WriteInfo{}, &GuardError{Kind: "write", Detail: "RETURNING is not allowed"}
	}
	schema, table, err := checkWriteRelation(stmt.Relation)
	if err != nil {
		return WriteInfo{}, err
	}
	if stmt.WhereClause == nil {
		return WriteInfo{}, &GuardError{Kind: "write", Detail: "DELETE requires WHERE"}
	}
	if err := checkWriteExpr(stmt.WhereClause, true, false); err != nil {
		return WriteInfo{}, err
	}
	where, err := deparseWhere(stmt.WhereClause)
	if err != nil {
		return WriteInfo{}, err
	}
	return WriteInfo{Kind: "delete", Table: table, Schema: schema, WhereSQL: where}, nil
}

func checkWriteExpr(node *pg_query.Node, allowColumn, insertValues bool) error {
	if node == nil {
		return &GuardError{Kind: "write", Detail: "empty expression"}
	}
	return walkMessages(node.ProtoReflect(), func(message protoreflect.Message) error {
		if typeName, ok := message.Interface().(*pg_query.TypeName); ok {
			return resolveTypeName(typeName)
		}
		current, ok := message.Interface().(*pg_query.Node)
		if !ok {
			return nil
		}
		name := nodeName(current)
		if name == "" {
			return nil
		}
		if name == "func_call" || name == "sqlvalue_function" || name == "sub_link" {
			return &GuardError{Kind: "write", Detail: "functions are not allowed"}
		}
		if !writeAllowedNodes[name] {
			return &GuardError{Kind: "write", Detail: name}
		}
		switch {
		case current.GetColumnRef() != nil:
			if !allowColumn {
				return &GuardError{Kind: "write", Detail: "column reference is not allowed in VALUES"}
			}
			if err := checkWriteColumnRef(current.GetColumnRef()); err != nil {
				return err
			}
		case current.GetAExpr() != nil:
			expr := current.GetAExpr()
			if insertValues {
				if expr.Kind != pg_query.A_Expr_Kind_AEXPR_OP {
					return &GuardError{Kind: "write", Detail: "VALUES allows only arithmetic"}
				}
				if len(expr.Name) != 1 || expr.Name[0].GetString_() == nil ||
					!arithmeticOperators[expr.Name[0].GetString_().Sval] {
					return &GuardError{Kind: "write", Detail: "operator is not allowed"}
				}
				return nil
			}
			if err := checkOperatorExpr(expr); err != nil {
				return err
			}
			if expr.Kind == pg_query.A_Expr_Kind_AEXPR_OP_ANY ||
				expr.Kind == pg_query.A_Expr_Kind_AEXPR_OP_ALL ||
				expr.Kind == pg_query.A_Expr_Kind_AEXPR_NULLIF {
				return &GuardError{Kind: "write", Detail: "operator is not allowed"}
			}
		}
		return nil
	})
}

func checkWriteColumnRef(ref *pg_query.ColumnRef) error {
	if len(ref.Fields) == 0 {
		return &GuardError{Kind: "write", Detail: "empty column"}
	}
	for _, field := range ref.Fields {
		name := field.GetString_()
		if name == nil || name.Sval == "" {
			return &GuardError{Kind: "write", Detail: "column reference is invalid"}
		}
	}
	return nil
}

func resolveTypeName(typeName *pg_query.TypeName) error {
	name, err := typeNameString(typeName.Names)
	if err != nil {
		return err
	}
	if !allowedTypes[name] {
		return &GuardError{Kind: "type", Detail: name}
	}
	return nil
}

func deparseExpr(node *pg_query.Node) (string, error) {
	tree, err := pg_query.Parse("SELECT 1")
	if err != nil {
		return "", &GuardError{Kind: "parse", Detail: firstLine(err.Error())}
	}
	stmt := tree.Stmts[0].Stmt.GetSelectStmt()
	stmt.TargetList = []*pg_query.Node{{Node: &pg_query.Node_ResTarget{ResTarget: &pg_query.ResTarget{Val: node}}}}
	result, err := pg_query.Deparse(tree)
	if err != nil {
		return "", &GuardError{Kind: "parse", Detail: "canonical form: " + firstLine(err.Error())}
	}
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(result), "SELECT ")), nil
}

func deparseWhere(node *pg_query.Node) (string, error) {
	tree, err := pg_query.Parse("SELECT 1 WHERE true")
	if err != nil {
		return "", &GuardError{Kind: "parse", Detail: firstLine(err.Error())}
	}
	stmt := tree.Stmts[0].Stmt.GetSelectStmt()
	stmt.WhereClause = node
	result, err := pg_query.Deparse(tree)
	if err != nil {
		return "", &GuardError{Kind: "parse", Detail: "canonical form: " + firstLine(err.Error())}
	}
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(result), "SELECT 1 WHERE ")), nil
}
