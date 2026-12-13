package db_test

import (
	"context"
	"strings"
	"testing"

	"gyver/internal/db"
	"gyver/internal/db/dbtest"
)

// testMigrationsDir is the real migrations directory at the repo root,
// relative to this package's test working directory.
const testMigrationsDir = "../../migrations"

func TestMigrate_Idempotent(t *testing.T) {
	d := dbtest.Scratch(t)
	ctx := context.Background()
	if err := db.Migrate(ctx, d.SQL, testMigrationsDir); err != nil {
		t.Fatalf("migrate #1: %v", err)
	}
	var before int
	if err := d.SQL.QueryRow(`SELECT count(*) FROM goose_db_version`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	// The second run must be a no-op: no new version rows, no error.
	if err := db.Migrate(ctx, d.SQL, testMigrationsDir); err != nil {
		t.Fatalf("migrate #2: %v", err)
	}
	var after int
	if err := d.SQL.QueryRow(`SELECT count(*) FROM goose_db_version`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Errorf("second run changed goose_db_version: %d -> %d version rows", before, after)
	}
	var n int
	if err := d.SQL.QueryRow(`SELECT count(*) FROM information_schema.tables WHERE table_name = 'river_job'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("river_job missing")
	}
}

func TestMigrate_BogusDir(t *testing.T) {
	d := dbtest.Scratch(t)
	dir := t.TempDir() + "/no-such-migrations"
	err := db.Migrate(context.Background(), d.SQL, dir)
	if err == nil {
		t.Fatal("want an error for a missing migrations dir")
	}
	if !strings.Contains(err.Error(), dir) {
		t.Errorf("error should name the path %q, got: %v", dir, err)
	}
}

func TestNormCompany(t *testing.T) {
	d := dbtest.New(t)
	cases := map[string]string{
		"ACME S.p.A.":      "acme",
		"acme spa":         "acme",
		"Acme  SPA":        "acme",
		"Rossi S.r.l.":     "rossi",
		"Società Ü Srl":    "societa u",
		"Foo GmbH":         "foo",
		"Bar Ltd":          "bar",
		"Baz S.n.c.":       "baz",
		"Beta & Gamma srl": "beta gamma",
	}
	for in, want := range cases {
		var got string
		if err := d.SQL.QueryRow(`SELECT norm_company($1)`, in).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("norm_company(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormPerson(t *testing.T) {
	d := dbtest.New(t)
	var got string
	if err := d.SQL.QueryRow(`SELECT norm_person('Mário','De  Luca')`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	// The key ignores name order: tokens are sorted, so a sheet writing
	// "Surname Name" keys the same person as one writing "Name Surname".
	if got != "de luca mario" {
		t.Fatalf("got %q", got)
	}
	for _, p := range [][4]string{
		{"Andrea", "Fabbri", "Fabbri", "Andrea"},
		{"Mário", "De  Luca", "De Luca", "Mario"},
	} {
		var a, b string
		if err := d.SQL.QueryRow(`SELECT norm_person($1,$2), norm_person($3,$4)`, p[0], p[1], p[2], p[3]).Scan(&a, &b); err != nil {
			t.Fatal(err)
		}
		if a != b {
			t.Errorf("norm_person(%q,%q) = %q, norm_person(%q,%q) = %q, want equal", p[0], p[1], a, p[2], p[3], b)
		}
	}
	if err := d.SQL.QueryRow(`SELECT norm_am('  Gïulia   Bianchi ')`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "giulia bianchi" {
		t.Fatalf("norm_am got %q", got)
	}
}
