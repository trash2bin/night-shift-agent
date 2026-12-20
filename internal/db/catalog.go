// catalog.go: чтение метаданных таблиц, PK, триггеров и FK для предпросмотра DML.
package db

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
)

type catalogTable struct {
	OID        string
	Schema     string
	Name       string
	Kind       string
	PK         []string
	Parent     *catalogTable
	ChildCols  []string
	ParentCols []string
}

func (t *catalogTable) qualified() string {
	return quoteIdent(t.Schema) + "." + quoteIdent(t.Name)
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func quoteLiteral(value string) string {
	return `'` + strings.ReplaceAll(value, `'`, `''`) + `'`
}

type fkInfo struct {
	Schema     string   `json:"schema"`
	Table      string   `json:"table"`
	OID        string   `json:"oid"`
	Del        string   `json:"del"`
	Upd        string   `json:"upd"`
	ChildCols  []string `json:"child_cols"`
	ParentCols []string `json:"parent_cols"`
}

func (a *Adapter) resolveTable(
	ctx context.Context, ep Endpoint, schema, table string, observe ObserveFunc,
) (*catalogTable, error) {
	query := queryText("catalog_table_lookup", quoteLiteral(table))
	if schema != "" {
		query = queryText("catalog_table_lookup_schema", quoteLiteral(table), quoteLiteral(schema))
	}
	cols, rows, err := a.runInternal(ctx, ep, query, observe)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, &GuardError{Kind: "table", Detail: table + " does not exist"}
	}
	row := rows[0]
	index := columnIndex(cols)
	result := &catalogTable{
		OID:    rowField(index, row, "oid"),
		Schema: rowField(index, row, "schema"),
		Name:   rowField(index, row, "name"),
	}
	if result.OID == "" || result.Schema == "" || result.Name == "" {
		return nil, &GuardError{Kind: "table", Detail: table + " does not exist"}
	}
	return result, nil
}

func (a *Adapter) loadTableMeta(ctx context.Context, ep Endpoint, table *catalogTable, observe ObserveFunc) error {
	oid := quoteLiteral(table.OID)
	pkQuery := queryText("catalog_primary_key", oid)
	cols, rows, err := a.runInternal(ctx, ep, pkQuery, observe)
	if err != nil {
		return err
	}
	index := columnIndex(cols)
	if _, ok := index["name"]; !ok {
		return &GuardError{Kind: "table", Detail: "primary key lookup failed"}
	}
	table.PK = nil
	for _, row := range rows {
		if name := rowField(index, row, "name"); name != "" {
			table.PK = append(table.PK, name)
		}
	}
	if len(table.PK) == 0 {
		return &GuardError{Kind: "table", Detail: table.Schema + "." + table.Name + " has no primary key"}
	}
	triggerQuery := queryText("catalog_trigger", oid)
	_, triggerRows, err := a.runInternal(ctx, ep, triggerQuery, observe)
	if err != nil {
		return err
	}
	if len(triggerRows) > 0 {
		return &GuardError{Kind: "trigger", Detail: "trigger is not supported"}
	}
	return nil
}

func (a *Adapter) foreignKeys(
	ctx context.Context, ep Endpoint, table *catalogTable, observe ObserveFunc,
) ([]fkInfo, error) {
	query := queryText("catalog_foreign_keys", quoteLiteral(table.OID))
	cols, rows, err := a.runInternal(ctx, ep, query, observe)
	if err != nil {
		return nil, err
	}
	index := columnIndex(cols)
	if _, ok := index["info"]; !ok {
		return nil, nil
	}
	out := make([]fkInfo, 0, len(rows))
	for _, row := range rows {
		raw := rowField(index, row, "info")
		if raw == "" {
			continue
		}
		var fk fkInfo
		if err := json.Unmarshal([]byte(raw), &fk); err != nil {
			return nil, &PreconditionError{Detail: "invalid foreign key metadata"}
		}
		out = append(out, fk)
	}
	return out, nil
}

func (a *Adapter) collectCascades(
	ctx context.Context, ep Endpoint, parent *catalogTable,
	visited map[string]bool, observe ObserveFunc,
) ([]*catalogTable, error) {
	fks, err := a.foreignKeys(ctx, ep, parent, observe)
	if err != nil {
		return nil, err
	}
	var out []*catalogTable
	for _, fk := range fks {
		if cascadeUpdate(fk) {
			return nil, &GuardError{Kind: "cascade", Detail: "cascade is not supported"}
		}
		if fk.Del == "n" || fk.Del == "d" {
			return nil, &GuardError{Kind: "cascade", Detail: "cascade is not supported"}
		}
		if fk.Del != "c" {
			continue
		}
		child := &catalogTable{
			OID: fk.OID, Schema: fk.Schema, Name: fk.Table, Kind: "cascade",
			Parent:     parent,
			ChildCols:  append([]string(nil), fk.ChildCols...),
			ParentCols: append([]string(nil), fk.ParentCols...),
		}
		if len(child.ChildCols) == 0 || len(child.ChildCols) != len(child.ParentCols) {
			return nil, &GuardError{Kind: "cascade", Detail: "cascade mapping is invalid"}
		}
		if visited[child.OID] {
			continue
		}
		visited[child.OID] = true
		if err := a.loadTableMeta(ctx, ep, child, observe); err != nil {
			return nil, err
		}
		out = append(out, child)
		nested, err := a.collectCascades(ctx, ep, child, visited, observe)
		if err != nil {
			return nil, err
		}
		out = append(out, nested...)
	}
	return out, nil
}

func (a *Adapter) checkUpdateCascades(
	ctx context.Context, ep Endpoint, table *catalogTable, observe ObserveFunc,
) error {
	fks, err := a.foreignKeys(ctx, ep, table, observe)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(fks, cascadeUpdate) {
		return &GuardError{Kind: "cascade", Detail: "cascade is not supported"}
	}
	return nil
}

func cascadeUpdate(fk fkInfo) bool {
	return fk.Upd == "c" || fk.Upd == "n" || fk.Upd == "d"
}

func tableCondition(table *catalogTable, info WriteInfo) string {
	if table.Parent == nil {
		if info.Kind == "insert" {
			return ""
		}
		return info.WhereSQL
	}
	parentCond := tableCondition(table.Parent, info)
	return queryText("read_cascade_condition",
		strings.Join(quoteIdents(table.ChildCols), ", "),
		strings.Join(quoteIdents(table.ParentCols), ", "),
		table.Parent.qualified(), parentCond)
}

func (a *Adapter) prepareTarget(
	ctx context.Context, ep Endpoint, info WriteInfo, observe ObserveFunc,
) (*catalogTable, []*catalogTable, error) {
	target, err := a.resolveTable(ctx, ep, info.Schema, info.Table, observe)
	if err != nil {
		return nil, nil, err
	}
	target.Kind = "target"
	if err := a.loadTableMeta(ctx, ep, target, observe); err != nil {
		return nil, nil, err
	}
	if info.Kind == "update" {
		for _, col := range info.Columns {
			for _, pk := range target.PK {
				if strings.EqualFold(col, pk) {
					return nil, nil, &GuardError{Kind: "write", Detail: "UPDATE of primary key is not allowed"}
				}
			}
		}
		if err := a.checkUpdateCascades(ctx, ep, target, observe); err != nil {
			return nil, nil, err
		}
	}
	tables := []*catalogTable{target}
	if info.Kind == "delete" {
		visited := map[string]bool{target.OID: true}
		cascades, err := a.collectCascades(ctx, ep, target, visited, observe)
		if err != nil {
			return nil, nil, err
		}
		tables = append(tables, cascades...)
	}
	return target, tables, nil
}

func quoteIdents(names []string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = quoteIdent(name)
	}
	return out
}

func rowField(cols map[string]int, row []string, name string) string {
	pos, ok := cols[name]
	if !ok || pos >= len(row) {
		return ""
	}
	return row[pos]
}
