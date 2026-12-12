package db_test

import (
	"strings"
	"testing"

	"gyver/internal/db"
	"gyver/internal/db/dbtest"
)

func mustID(t *testing.T, d *db.DB, q string, args ...any) string {
	t.Helper()
	var id string
	if err := d.SQL.QueryRow(q, args...).Scan(&id); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return id
}

func wantCode(t *testing.T, d *db.DB, code, q string, args ...any) {
	t.Helper()
	_, err := d.SQL.Exec(q, args...)
	if err == nil {
		t.Fatalf("expected %s, got success: %s", code, q)
	}
	if got := db.PgCode(err); got != code {
		t.Fatalf("expected %s, got %s (%v): %s", code, got, err, q)
	}
}

type fx struct{ client, cand, am string }

func seed(t *testing.T, d *db.DB) fx {
	t.Helper()
	return fx{
		client: mustID(t, d, `INSERT INTO clients (name, fee_percentage) VALUES ('Acme', 20) RETURNING id`),
		cand:   mustID(t, d, `INSERT INTO candidates (first_name, last_name) VALUES ('Mario','Rossi') RETURNING id`),
		am:     mustID(t, d, `INSERT INTO account_managers (name) VALUES ('Anna') RETURNING id`),
	}
}

func TestPlacementChecks(t *testing.T) {
	d := dbtest.New(t)
	f := seed(t, d)
	ins := `INSERT INTO placements (client_id, candidate_id, account_manager_id, signed_at, start_date, end_date, fee_percentage)
	        VALUES ($1,$2,$3,$4,$5,$6,20)`
	wantCode(t, d, "23514", ins, f.client, f.cand, f.am, "2026-03-01", "2026-05-01", "2026-04-01")
	if _, err := d.SQL.Exec(ins, f.client, f.cand, f.am, "2026-03-01", "2026-05-01", nil); err != nil {
		t.Fatal(err)
	}
	wantCode(t, d, "23505", ins, f.client, f.cand, f.am, "2026-03-01", nil, nil)
	wantCode(t, d, "23503", `DELETE FROM clients WHERE id = $1`, f.client)
}

func TestSubscriptionRenewalDay(t *testing.T) {
	d := dbtest.New(t)
	f := seed(t, d)
	ins := `INSERT INTO subscriptions (client_id, amount, renewal_day, started_at) VALUES ($1, 100, $2, '2026-01-01')`
	wantCode(t, d, "23514", ins, f.client, 29)
	if _, err := d.SQL.Exec(ins, f.client, 28); err != nil {
		t.Fatal(err)
	}
}

func TestInvoiceChargeOnePerPlacement(t *testing.T) {
	d := dbtest.New(t)
	f := seed(t, d)
	pl := mustID(t, d, `INSERT INTO placements (client_id, candidate_id, account_manager_id, signed_at, fee_percentage)
		VALUES ($1,$2,$3,'2026-03-01',20) RETURNING id`, f.client, f.cand, f.am)
	inv := mustID(t, d, `INSERT INTO invoices (client_id, kind) VALUES ($1,'placement') RETURNING id`, f.client)
	ins := `INSERT INTO invoice_charges (invoice_id, placement_id, description, amount) VALUES ($1,$2,'fee',100)`
	if _, err := d.SQL.Exec(ins, inv, pl); err != nil {
		t.Fatal(err)
	}
	wantCode(t, d, "23505", ins, inv, pl)
}

func TestOneCommittingImport(t *testing.T) {
	d := dbtest.New(t)
	ins := `INSERT INTO import_jobs (file_name, file_ext, file_size, upload_id, storage_key, status)
	        VALUES ('a.xlsx','xlsx',1,$1,'k','committing')`
	if _, err := d.SQL.Exec(ins, "u1"); err != nil {
		t.Fatal(err)
	}
	_, err := d.SQL.Exec(ins, "u2")
	if db.PgCode(err) != "23505" || !strings.Contains(err.Error(), "one_committing_import") {
		t.Fatalf("got %v", err)
	}
}

func TestFileShaUnique(t *testing.T) {
	d := dbtest.New(t)
	ins := `INSERT INTO import_jobs (file_name, file_ext, file_size, upload_id, storage_key, file_sha256, status)
	        VALUES ('a.xlsx','xlsx',1,$1,'k','\x0102',$2)`
	id := mustID(t, d, ins+` RETURNING id`, "u1", "uploaded")
	wantCode(t, d, "23505", ins, "u2", "uploaded")
	if _, err := d.SQL.Exec(`UPDATE import_jobs SET status='cancelled' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SQL.Exec(ins, "u2", "uploaded"); err != nil {
		t.Fatal(err)
	}
}

func TestConflictOwnerCheck(t *testing.T) {
	d := dbtest.New(t)
	job := mustID(t, d, `INSERT INTO import_jobs (file_name, file_ext, file_size, upload_id, storage_key)
		VALUES ('a.xlsx','xlsx',1,'u1','k') RETURNING id`)
	if _, err := d.SQL.Exec(`INSERT INTO import_records (import_job_id, seq, kind, data, source_rows)
		VALUES ($1, 1, 'placement', '{}', '{2}')`, job); err != nil {
		t.Fatal(err)
	}
	match := mustID(t, d, `INSERT INTO import_matches (import_job_id, entity, source_key, source_display, variants, row_count)
		VALUES ($1,'client','acme','Acme','{Acme}',1) RETURNING id`, job)
	ins := `INSERT INTO import_conflicts (import_job_id, kind, entity, record_seq, import_match_id, field, source_rows)
	        VALUES ($1,'db_vs_file','placement',$2,$3,'start_date','{2}')`
	wantCode(t, d, "23514", ins, job, 1, match)
	wantCode(t, d, "23514", ins, job, nil, nil)
	if _, err := d.SQL.Exec(ins, job, 1, nil); err != nil {
		t.Fatal(err)
	}
	// composite FK: unknown record seq is rejected
	wantCode(t, d, "23503", ins, job, 99, nil)
}

func TestMergeCheck(t *testing.T) {
	d := dbtest.New(t)
	job := mustID(t, d, `INSERT INTO import_jobs (file_name, file_ext, file_size, upload_id, storage_key)
		VALUES ('a.xlsx','xlsx',1,'u1','k') RETURNING id`)
	wantCode(t, d, "23514", `INSERT INTO import_matches (import_job_id, entity, source_key, source_display, variants, row_count, decision)
		VALUES ($1,'client','acme','Acme','{Acme}',1,'merge')`, job)
}

func TestTrigramIndexUsed(t *testing.T) {
	d := dbtest.New(t)
	ctx := t.Context()
	conn, err := d.SQL.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `SET enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	rows, err := conn.QueryContext(ctx, `EXPLAIN SELECT id FROM clients WHERE norm_company(name) % 'acme'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(l + "\n")
	}
	if !strings.Contains(plan.String(), "clients_name_trgm_idx") {
		t.Fatalf("plan:\n%s", plan.String())
	}
}

func TestDeleteJobCascadesWithMerges(t *testing.T) {
	d := dbtest.New(t)
	job := mustID(t, d, `INSERT INTO import_jobs (file_name, file_ext, file_size, upload_id, storage_key)
		VALUES ('a.xlsx','xlsx',1,'u1','k') RETURNING id`)
	tgt := mustID(t, d, `INSERT INTO import_matches (import_job_id, entity, source_key, source_display, variants, row_count)
		VALUES ($1,'client','acme','Acme','{Acme}',1) RETURNING id`, job)
	if _, err := d.SQL.Exec(`INSERT INTO import_matches (import_job_id, entity, source_key, source_display, variants, row_count, decision, merged_into)
		VALUES ($1,'client','acme2','Acme2','{Acme2}',1,'merge',$2)`, job, tgt); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SQL.Exec(`DELETE FROM import_jobs WHERE id = $1`, job); err != nil {
		t.Fatal(err)
	}
}
