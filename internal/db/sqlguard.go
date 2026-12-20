// sqlguard.go: проверка read/write SQL через pg_query_go/v6, канонический deparse и закрытые allowlist.
package db

import (
	"strings"

	pg_query "github.com/pganalyze/pg_query_go/v6"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// ReadCheck — проверенный read-only запрос и его обёртка с серверным лимитом строк.
type ReadCheck struct {
	Canonical string
	SQL       string
	MaxRows   int
}

// WriteInfo — метаданные проверенного однотабличного DML.
type WriteInfo struct {
	Kind      string
	Table     string
	Schema    string
	WhereSQL  string
	Columns   []string
	Values    []map[string]string
	Canonical string
}

// Проверяет простой SELECT, деплексирует его и оборачивает серверным LIMIT maxRows+1.
func CheckRead(raw string, maxRows int) (ReadCheck, error) {
	if maxRows < 1 {
		return ReadCheck{}, &GuardError{Kind: "limit", Detail: "max rows must be positive"}
	}
	tree, err := pg_query.Parse(raw)
	if err != nil {
		return ReadCheck{}, &GuardError{Kind: "parse", Detail: firstLine(err.Error())}
	}
	if len(tree.Stmts) == 0 {
		return ReadCheck{}, &GuardError{Kind: "parse", Detail: "empty query"}
	}
	if len(tree.Stmts) != 1 {
		return ReadCheck{}, &GuardError{Kind: "not-select", Detail: "one statement is allowed"}
	}
	stmt := tree.Stmts[0].Stmt.GetSelectStmt()
	if stmt == nil {
		return ReadCheck{}, &GuardError{Kind: "not-select", Detail: nodeName(tree.Stmts[0].Stmt)}
	}
	if err := checkReadShape(stmt); err != nil {
		return ReadCheck{}, err
	}
	if err := validateReadTree(tree); err != nil {
		return ReadCheck{}, err
	}
	canonical, err := pg_query.Deparse(tree)
	if err != nil {
		return ReadCheck{}, &GuardError{Kind: "parse", Detail: "canonical form: " + firstLine(err.Error())}
	}
	canonical = trimStatement(canonical)
	if err := verifyCanonicalRead(canonical); err != nil {
		return ReadCheck{}, err
	}
	wrapped := queryText("read_wrap", canonical, maxRows+1)
	if _, err := pg_query.Parse(wrapped); err != nil {
		return ReadCheck{}, &GuardError{Kind: "parse", Detail: "wrapped query is invalid"}
	}
	return ReadCheck{Canonical: canonical, SQL: wrapped, MaxRows: maxRows}, nil
}

func checkReadShape(stmt *pg_query.SelectStmt) error {
	switch {
	case stmt.WithClause != nil:
		return &GuardError{Kind: "node", Detail: "WITH"}
	case stmt.Op != pg_query.SetOperation_SETOP_NONE:
		return &GuardError{Kind: "node", Detail: "set operation"}
	case stmt.IntoClause != nil:
		return &GuardError{Kind: "node", Detail: "SELECT INTO"}
	case len(stmt.LockingClause) > 0:
		return &GuardError{Kind: "node", Detail: "row locking"}
	case len(stmt.WindowClause) > 0:
		return &GuardError{Kind: "node", Detail: "window"}
	case len(stmt.ValuesLists) > 0:
		return &GuardError{Kind: "node", Detail: "VALUES"}
	}
	return nil
}

func checkReadRelation(rv *pg_query.RangeVar) error {
	if rv == nil || rv.Relname == "" {
		return &GuardError{Kind: "relation", Detail: "empty relation"}
	}
	if rv.Catalogname != "" {
		return &GuardError{Kind: "relation", Detail: rv.Catalogname}
	}
	rel := strings.ToLower(rv.Relname)
	schema := strings.ToLower(rv.Schemaname)
	if deniedRelations[rel] || strings.HasPrefix(rel, "pg_largeobject") ||
		strings.HasPrefix(rel, "pg_toast") || schema == "pg_toast" ||
		strings.HasPrefix(schema, "pg_toast") {
		return &GuardError{Kind: "relation", Detail: rv.Relname}
	}
	if strings.HasPrefix(rel, "pg_") && !allowedCatalogRelations[rel] &&
		(schema == "" || schema == "pg_catalog") {
		return &GuardError{Kind: "relation", Detail: rv.Relname}
	}
	return nil
}

func checkReadFunction(call *pg_query.FuncCall) error {
	if call.Over != nil || call.AggFilter != nil || call.AggWithinGroup {
		return &GuardError{Kind: "function", Detail: "window or aggregate modifier"}
	}
	name, err := functionName(call)
	if err != nil {
		return err
	}
	if deniedReadFunctions[name] {
		return &GuardError{Kind: "function", Detail: name}
	}
	if !allowedFunctions[name] {
		return &GuardError{Kind: "function", Detail: name}
	}
	return nil
}

func functionName(call *pg_query.FuncCall) (string, error) {
	parts := make([]string, 0, len(call.Funcname))
	for _, field := range call.Funcname {
		if field.GetString_() == nil {
			return "", &GuardError{Kind: "function", Detail: "name is not a string"}
		}
		parts = append(parts, strings.ToLower(field.GetString_().Sval))
	}
	switch len(parts) {
	case 1:
		return parts[0], nil
	case 2:
		if parts[0] != "pg_catalog" {
			return "", &GuardError{Kind: "function", Detail: strings.Join(parts, ".")}
		}
		return parts[1], nil
	default:
		return "", &GuardError{Kind: "function", Detail: strings.Join(parts, ".")}
	}
}

func checkOperatorExpr(expr *pg_query.A_Expr) error {
	switch expr.Kind {
	case pg_query.A_Expr_Kind_AEXPR_OP,
		pg_query.A_Expr_Kind_AEXPR_OP_ANY,
		pg_query.A_Expr_Kind_AEXPR_OP_ALL:
		return checkOperatorName(expr.Name)
	default:
		return nil
	}
}

func checkOperatorName(name []*pg_query.Node) error {
	if len(name) != 1 {
		parts := make([]string, 0, len(name))
		for _, field := range name {
			if symbol := field.GetString_(); symbol != nil {
				parts = append(parts, symbol.Sval)
			}
		}
		return &GuardError{Kind: "operator", Detail: strings.Join(parts, ".")}
	}
	symbol := name[0].GetString_()
	if symbol == nil {
		return &GuardError{Kind: "operator", Detail: "name is not a string"}
	}
	if !allowedOperators[strings.ToLower(symbol.Sval)] {
		return &GuardError{Kind: "operator", Detail: symbol.Sval}
	}
	return nil
}

func validateReadTree(tree *pg_query.ParseResult) error {
	if err := walkTree(tree, validateReadNode); err != nil {
		return err
	}
	return walkMessages(tree.ProtoReflect(), func(message protoreflect.Message) error {
		typeName, ok := message.Interface().(*pg_query.TypeName)
		if !ok {
			return nil
		}
		name, err := typeNameString(typeName.Names)
		if err != nil {
			return err
		}
		if !allowedTypes[name] {
			return &GuardError{Kind: "type", Detail: name}
		}
		return nil
	})
}

func validateReadNode(node *pg_query.Node) error {
	name := nodeName(node)
	if !readAllowedNodes[name] {
		return &GuardError{Kind: "node", Detail: name}
	}
	switch {
	case node.GetRangeVar() != nil:
		return checkReadRelation(node.GetRangeVar())
	case node.GetFuncCall() != nil:
		return checkReadFunction(node.GetFuncCall())
	case node.GetAExpr() != nil:
		return checkOperatorExpr(node.GetAExpr())
	case node.GetSqlvalueFunction() != nil:
		if node.GetSqlvalueFunction().Op == pg_query.SQLValueFunctionOp_SQLVALUE_FUNCTION_OP_UNDEFINED {
			return &GuardError{Kind: "node", Detail: "sql value function"}
		}
	}
	return nil
}

func typeNameString(names []*pg_query.Node) (string, error) {
	parts := make([]string, 0, len(names))
	for _, name := range names {
		field := name.GetString_()
		if field == nil {
			return "", &GuardError{Kind: "type", Detail: "name is not a string"}
		}
		parts = append(parts, strings.ToLower(field.Sval))
	}
	if len(parts) == 2 && parts[0] == "pg_catalog" {
		parts = parts[1:]
	}
	if len(parts) != 1 {
		return "", &GuardError{Kind: "type", Detail: strings.Join(parts, ".")}
	}
	return parts[0], nil
}

func verifyCanonicalRead(canonical string) error {
	tree, err := pg_query.Parse(canonical)
	if err != nil {
		return &GuardError{Kind: "parse", Detail: "canonical form: " + firstLine(err.Error())}
	}
	if len(tree.Stmts) != 1 || tree.Stmts[0].Stmt.GetSelectStmt() == nil {
		return &GuardError{Kind: "parse", Detail: "canonical form is not a single SELECT"}
	}
	if err := checkReadShape(tree.Stmts[0].Stmt.GetSelectStmt()); err != nil {
		return err
	}
	return validateReadTree(tree)
}

func firstLine(text string) string {
	if index := strings.IndexByte(text, '\n'); index >= 0 {
		text = text[:index]
	}
	text = strings.TrimSpace(text)
	if len(text) > 100 {
		text = text[:100]
	}
	return text
}
