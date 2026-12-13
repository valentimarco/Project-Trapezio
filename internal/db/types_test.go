package db_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"gyver/internal/db"
	"gyver/internal/db/dbtest"
)

// TestNativeArrayScan pins pgx's native array handling through database/sql:
// plain []string and []int64 scan and bind without helper types, so the old
// TextArray/IntArray wrappers can stay deleted. NULL arrays scan into a nil
// slice (no COALESCE needed), though every array column in the migrations is
// NOT NULL today.
func TestNativeArrayScan(t *testing.T) {
	d := dbtest.New(t)
	if _, err := d.SQL.Exec(`CREATE TABLE a (v text[] NOT NULL, i bigint[] NOT NULL, n text[])`); err != nil {
		t.Fatal(err)
	}
	in := []string{"a", "b c", "ü", `q"uo\te`}
	ints := []int64{1, 2, 3}
	if _, err := d.SQL.Exec(`INSERT INTO a (v, i, n) VALUES ($1, $2, NULL)`, in, ints); err != nil {
		t.Fatal(err)
	}
	var out []string
	var oi []int64
	var nilOut []string
	if err := d.SQL.QueryRow(`SELECT v, i, n FROM a`).Scan(&out, &oi, &nilOut); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) || !reflect.DeepEqual(ints, oi) || nilOut != nil {
		t.Fatalf("%v %v %v", out, oi, nilOut)
	}
}

func TestJSONB_RoundTrip(t *testing.T) {
	d := dbtest.New(t)
	if _, err := d.SQL.Exec(`CREATE TABLE j (v jsonb)`); err != nil {
		t.Fatal(err)
	}
	in := db.JSONB[map[string]any]{V: map[string]any{"a": "x", "n": float64(3), "l": []any{"p", true}}}
	if _, err := d.SQL.Exec(`INSERT INTO j (v) VALUES ($1)`, in); err != nil {
		t.Fatal(err)
	}
	var out db.JSONB[map[string]any]
	if err := d.SQL.QueryRow(`SELECT v FROM j`).Scan(&out); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in.V, out.V) {
		t.Fatalf("%v != %v", in.V, out.V)
	}
}

// A JSONB field in an API response renders as its value: GET /imports/:id
// served the report as {"V": {...}} because the wrapper had no MarshalJSON.
func TestJSONB_MarshalJSONIsTheValue(t *testing.T) {
	got, err := json.Marshal(struct {
		Report db.JSONB[map[string]any] `json:"report"`
	}{db.JSONB[map[string]any]{V: map[string]any{"counts": map[string]any{"committed_records": 3}}}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"report":{"counts":{"committed_records":3}}}`; string(got) != want {
		t.Fatalf("json = %s, want %s", got, want)
	}
}
