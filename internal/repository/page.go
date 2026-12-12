// Package repository holds repositories for the core entities. Every method
// takes a dbx.Builder so it works on both *dbx.DB and *dbx.Tx.
package repository

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/pocketbase/dbx"
)

const (
	DefaultLimit = 50
	MaxLimit     = 200
)

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("store: not found")

// Page is a limit/offset window.
type Page struct{ Limit, Offset int }

// Normalize applies the default and maximum limit.
func (p Page) Normalize() Page {
	if p.Limit <= 0 {
		p.Limit = DefaultLimit
	}
	if p.Limit > MaxLimit {
		p.Limit = MaxLimit
	}
	if p.Offset < 0 {
		p.Offset = 0
	}
	return p
}

// List is one page of items plus the total number of matching rows.
type List[T any] struct {
	Items []T `json:"items"`
	Total int `json:"total"`
}

// likePattern builds a case-insensitive contains pattern, escaping % _ and \.
func likePattern(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(q) + "%"
}

// list runs a count and a page query. table, where and order must be constants.
func list[T any](ctx context.Context, b dbx.Builder, table, where, order string, params dbx.Params, p Page) (List[T], error) {
	p = p.Normalize()
	out := List[T]{Items: []T{}}
	if err := b.NewQuery("SELECT count(*) FROM " + table + " WHERE " + where).
		WithContext(ctx).Bind(params).Row(&out.Total); err != nil {
		return out, err
	}
	bound := dbx.Params{"limit": p.Limit, "offset": p.Offset}
	for k, v := range params {
		bound[k] = v
	}
	err := b.NewQuery("SELECT * FROM " + table + " WHERE " + where + " ORDER BY " + order + " LIMIT {:limit} OFFSET {:offset}").
		WithContext(ctx).Bind(bound).All(&out.Items)
	if out.Items == nil {
		out.Items = []T{}
	}
	return out, err
}

func one[T any](ctx context.Context, b dbx.Builder, sqlText string, params dbx.Params) (*T, error) {
	var v T
	err := b.NewQuery(sqlText).WithContext(ctx).Bind(params).One(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func del(ctx context.Context, b dbx.Builder, table string, id any) error {
	res, err := b.NewQuery("DELETE FROM " + table + " WHERE id = {:id}").
		WithContext(ctx).Bind(dbx.Params{"id": id}).Execute()
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	return nil
}
