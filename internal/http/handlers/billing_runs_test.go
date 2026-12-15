package handlers_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"gyver/internal/billing"
	"gyver/internal/config"
	"gyver/internal/db/dbtest"
	apphttp "gyver/internal/http"
	"gyver/internal/jobs"
	"gyver/internal/pipeline"
)

func setupBillingRunServer(t *testing.T) env {
	t.Helper()
	d := dbtest.New(t)
	ws := river.NewWorkers()
	billing.Register(ws, d)
	rc, err := jobs.New(d, jobs.Config{Workers: ws, Work: true, ChunkWorkers: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := jobs.Start(context.Background(), rc); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = jobs.Stop(ctx, rc)
	})
	srv := httptest.NewServer(apphttp.NewServer(apphttp.Deps{
		Config:   config.Config{},
		DB:       d,
		Importer: &pipeline.Deps{DB: d, River: rc},
	}))
	t.Cleanup(srv.Close)
	return env{srv: srv, db: d}
}

func mkDefaultTemplate(t *testing.T, e env) string {
	t.Helper()
	st, tpl := e.do(t, "POST", "/invoice-templates",
		`{"name":"Standard","body_html":"<p>x</p>","fields":[]}`)
	if st != 201 {
		t.Fatalf("template %d %v", st, tpl)
	}
	return tpl["id"].(string)
}

func waitBillingRun(t *testing.T, e env, id, want string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		st, m := e.do(t, "GET", "/billing-runs/"+id, "")
		if st == 200 && m["status"] == want {
			return m
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s did not reach %q: %d %v", id, want, st, m)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func countsOf(t *testing.T, run map[string]any) map[string]float64 {
	t.Helper()
	raw, ok := run["counts"].(map[string]any)
	if !ok {
		t.Fatalf("counts = %#v", run["counts"])
	}
	out := make(map[string]float64, len(raw))
	for k, v := range raw {
		n, ok := v.(float64)
		if !ok {
			t.Fatalf("count %s = %#v", k, v)
		}
		out[k] = n
	}
	return out
}

func TestBillingRuns_LifecycleCountsAndIdempotency(t *testing.T) {
	e := setupBillingRunServer(t)
	mkDefaultTemplate(t, e)

	_, ca := e.do(t, "POST", "/clients", `{"name":"Alpha","fee_percentage":"15"}`)
	clientA := ca["id"].(string)
	if st, m := e.do(t, "PUT", "/clients/"+clientA+"/rules", `{"rules":[]}`); st != 200 {
		t.Fatalf("rules A %d %v", st, m)
	}
	_, cb := e.do(t, "POST", "/clients", `{"name":"Beta","fee_percentage":"10"}`)
	clientB := cb["id"].(string)

	cand1 := sqlInsertID(t, e, `INSERT INTO candidates (first_name, last_name)
		VALUES ('Ada','Lovelace') RETURNING id`)
	cand2 := sqlInsertID(t, e, `INSERT INTO candidates (first_name, last_name)
		VALUES ('Grace','Hopper') RETURNING id`)
	cand3 := sqlInsertID(t, e, `INSERT INTO candidates (first_name, last_name)
		VALUES ('Alan','Turing') RETURNING id`)
	am := sqlInsertID(t, e, `INSERT INTO account_managers (name) VALUES ('Mario') RETURNING id`)

	plA := sqlInsertID(t, e, `INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, start_date, ral, fee_percentage, role)
		VALUES ($1,$2,$3,'2020-01-10','2020-01-15',35000,15,'Developer') RETURNING id`,
		clientA, cand1, am)
	plB := sqlInsertID(t, e, `INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, start_date, ral, fee_percentage, role)
		VALUES ($1,$2,$3,'2020-02-10','2020-02-15',10000,10,'Developer') RETURNING id`,
		clientB, cand2, am)
	plFuture := sqlInsertID(t, e, `INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, start_date, ral, fee_percentage, role)
		VALUES ($1,$2,$3,'2020-01-10', current_date + 30, 9999, 15, 'Lead') RETURNING id`,
		clientA, cand3, am)
	subA := sqlInsertID(t, e, `INSERT INTO subscriptions
		(client_id, amount, renewal_day, started_at)
		VALUES ($1,1200,5,'2020-01-01') RETURNING id`, clientA)

	// A live run blocks a new one with 409 billing_run_running and its id.
	liveID := sqlInsertID(t, e, `INSERT INTO billing_runs (trigger, status)
		VALUES ('manual','queued') RETURNING id`)
	st, m := e.do(t, "POST", "/billing-runs", "")
	if st != 409 || errCode(m) != "billing_run_running" {
		t.Fatalf("conflict: %d %v", st, m)
	}
	errBody := m["error"].(map[string]any)
	details, _ := errBody["details"].(map[string]any)
	if details["billing_run_id"] != liveID {
		t.Fatalf("details %v, want billing_run_id %s", details, liveID)
	}
	// Free the slot (the seeded row never had a job).
	sqlExec(t, e, `UPDATE billing_runs SET status = 'failed', error = 'seeded', finished_at = now() WHERE id = $1`, liveID)

	st, run := e.do(t, "POST", "/billing-runs", "")
	if st != 202 {
		t.Fatalf("start: %d %v", st, run)
	}
	for _, key := range []string{"id", "trigger", "status", "import_job_id", "counts", "error",
		"started_at", "finished_at", "created_at"} {
		if _, ok := run[key]; !ok {
			t.Errorf("run missing key %s: %v", key, run)
		}
	}
	if run["trigger"] != "manual" || run["status"] != "queued" || run["import_job_id"] != nil ||
		run["error"] != nil || run["started_at"] != nil || run["finished_at"] != nil {
		t.Fatalf("queued run shape %v", run)
	}
	zero := countsOf(t, run)
	for _, k := range []string{"created", "recalculated", "unchanged", "blocked", "ready_for_review"} {
		if zero[k] != 0 {
			t.Fatalf("queued count %s = %v", k, zero[k])
		}
	}
	runID := run["id"].(string)

	done := waitBillingRun(t, e, runID, "completed")
	if done["error"] != nil || done["started_at"] == nil || done["finished_at"] == nil {
		t.Fatalf("completed run fields %v", done)
	}
	c := countsOf(t, done)
	if c["created"] != 3 || c["recalculated"] != 0 || c["unchanged"] != 0 ||
		c["blocked"] != 1 || c["ready_for_review"] != 2 {
		t.Fatalf("counts = %v, want created 3, blocked 1, ready 2", c)
	}

	// Invoices: placement for A, placement for B, subscription for A.
	var invCount int
	if err := e.db.SQL.QueryRow(`SELECT count(*) FROM invoices`).Scan(&invCount); err != nil || invCount != 3 {
		t.Fatalf("invoices = %d err=%v, want 3", invCount, err)
	}
	var kindA, statusA, kindB, kindSub, runA, runB, runSub, calcA string
	if err := e.db.SQL.QueryRow(`SELECT i.kind::text, i.status::text, i.billing_run_id::text,
			COALESCE(i.calculated_at::text, '')
		FROM invoices i JOIN invoice_charges ch ON ch.invoice_id = i.id
		WHERE ch.placement_id = $1`, plA).Scan(&kindA, &statusA, &runA, &calcA); err != nil {
		t.Fatal(err)
	}
	if kindA != "placement" || statusA != "ready_for_review" || runA != runID || calcA == "" {
		t.Fatalf("A invoice kind=%s status=%s run=%s calc=%q", kindA, statusA, runA, calcA)
	}
	if err := e.db.SQL.QueryRow(`SELECT i.kind::text, i.billing_run_id::text
		FROM invoices i JOIN invoice_charges ch ON ch.invoice_id = i.id
		WHERE ch.placement_id = $1`, plB).Scan(&kindB, &runB); err != nil {
		t.Fatal(err)
	}
	if kindB != "placement" || runB != runID {
		t.Fatalf("B invoice kind=%s run=%s", kindB, runB)
	}
	if err := e.db.SQL.QueryRow(`SELECT i.kind::text, i.billing_run_id::text
		FROM invoices i JOIN invoice_charges ch ON ch.invoice_id = i.id
		WHERE ch.subscription_id = $1`, subA).Scan(&kindSub, &runSub); err != nil {
		t.Fatal(err)
	}
	if kindSub != "subscription" || runSub != runID {
		t.Fatalf("subscription invoice kind=%s run=%s", kindSub, runSub)
	}
	var periodStart, periodEnd, billingDate time.Time
	if err := e.db.SQL.QueryRow(`SELECT period_start, period_end, billing_date FROM invoices
		WHERE id = (SELECT invoice_id FROM invoice_charges WHERE subscription_id = $1)`, subA).
		Scan(&periodStart, &periodEnd, &billingDate); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	wantStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	wantEnd := wantStart.AddDate(0, 1, -1)
	if !periodStart.Equal(wantStart) || !periodEnd.Equal(wantEnd) {
		t.Fatalf("period %s..%s want %s..%s", periodStart, periodEnd, wantStart, wantEnd)
	}
	// Charge amounts via fee helper: 35000*15% = 5250, 10000*10% = 1000, sub 1200.
	for pid, want := range map[string]string{plA: "5250.00", plB: "1000.00"} {
		var amount string
		if err := e.db.SQL.QueryRow(`SELECT amount::text FROM invoice_charges WHERE placement_id = $1`, pid).
			Scan(&amount); err != nil || amount != want {
			t.Errorf("placement %s amount = %q (%v), want %s", pid, amount, err, want)
		}
	}
	var subAmount string
	if err := e.db.SQL.QueryRow(`SELECT amount::text FROM invoice_charges WHERE subscription_id = $1`, subA).
		Scan(&subAmount); err != nil || subAmount != "1200.00" {
		t.Fatalf("subscription charge amount = %q (%v)", subAmount, err)
	}
	var futureCharges int
	if err := e.db.SQL.QueryRow(`SELECT count(*) FROM invoice_charges WHERE placement_id = $1`, plFuture).
		Scan(&futureCharges); err != nil || futureCharges != 0 {
		t.Fatalf("future placement charged %d (%v)", futureCharges, err)
	}
	var kindBCheck string
	if err := e.db.SQL.QueryRow(`SELECT status::text FROM invoices i JOIN invoice_charges ch ON ch.invoice_id = i.id
		WHERE ch.placement_id = $1`, plB).Scan(&kindBCheck); err != nil || kindBCheck != "blocked" {
		t.Fatalf("B status = %q (%v), want blocked", kindBCheck, err)
	}

	// Completion notification: kind, title and contract payload.
	var n int
	if err := e.db.SQL.QueryRow(`SELECT count(*) FROM notifications WHERE kind = 'billing_run_completed'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("completed notifications = %d (%v)", n, err)
	}
	var title, payloadRaw string
	if err := e.db.SQL.QueryRow(`SELECT title, payload::text FROM notifications
		WHERE kind = 'billing_run_completed'`).Scan(&title, &payloadRaw); err != nil {
		t.Fatal(err)
	}
	if title != "Billing run done: 3 new, 1 blocked, 2 ready" {
		t.Fatalf("title = %q", title)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(payloadRaw), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["billing_run_id"] != runID || payload["trigger"] != "manual" || payload["error"] != nil {
		t.Fatalf("payload = %v", payload)
	}
	pc, ok := payload["counts"].(map[string]any)
	if !ok || pc["created"].(float64) != 3 || pc["blocked"].(float64) != 1 ||
		pc["ready_for_review"].(float64) != 2 {
		t.Fatalf("payload counts = %v", payload["counts"])
	}

	// A second run right after creates nothing; all open invoices are unchanged.
	st, run2 := e.do(t, "POST", "/billing-runs", "")
	if st != 202 {
		t.Fatalf("second start %d %v", st, run2)
	}
	done2 := waitBillingRun(t, e, run2["id"].(string), "completed")
	c2 := countsOf(t, done2)
	if c2["created"] != 0 || c2["recalculated"] != 0 || c2["unchanged"] != 3 ||
		c2["blocked"] != 1 || c2["ready_for_review"] != 2 {
		t.Fatalf("second counts = %v", c2)
	}
	if err := e.db.SQL.QueryRow(`SELECT count(*) FROM invoices`).Scan(&invCount); err != nil || invCount != 3 {
		t.Fatalf("invoices after second run = %d (%v)", invCount, err)
	}

	// List newest first with limit/offset, get 404.
	st, list := e.do(t, "GET", "/billing-runs?limit=2&offset=0", "")
	if st != 200 || list["total"].(float64) != 3 {
		t.Fatalf("list %d %v", st, list)
	}
	ids := listIDs(list)
	if len(ids) != 2 || ids[0] != run2["id"] || ids[1] != runID {
		t.Fatalf("list ids %v", ids)
	}
	st, list2 := e.do(t, "GET", "/billing-runs?limit=2&offset=2", "")
	if st != 200 || len(list2["items"].([]any)) != 1 {
		t.Fatalf("list offset %d %v", st, list2)
	}
	if st, m := e.do(t, "GET", "/billing-runs/0198a000-0000-7000-8000-000000000000", ""); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("unknown run %d %v", st, m)
	}
}

func TestBillingRuns_NeverTouchesIssuedOrPaid(t *testing.T) {
	e := setupBillingRunServer(t)
	mkDefaultTemplate(t, e)
	_, c := e.do(t, "POST", "/clients", `{"name":"Acme","fee_percentage":"15"}`)
	client := c["id"].(string)
	if st, m := e.do(t, "PUT", "/clients/"+client+"/rules", `{"rules":[]}`); st != 200 {
		t.Fatalf("rules %d %v", st, m)
	}
	cand := sqlInsertID(t, e, `INSERT INTO candidates (first_name, last_name)
		VALUES ('Ada','Lovelace') RETURNING id`)
	am := sqlInsertID(t, e, `INSERT INTO account_managers (name) VALUES ('Mario') RETURNING id`)
	// Two placements already on issued/paid invoices (NULL RAL, so a
	// recalculation would change their missing list) and one unbilled due.
	plIssued := sqlInsertID(t, e, `INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, start_date, ral, fee_percentage, role)
		VALUES ($1,$2,$3,'2020-01-10','2020-01-15',NULL,15,'Issued') RETURNING id`,
		client, cand, am)
	plPaid := sqlInsertID(t, e, `INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, start_date, ral, fee_percentage, role)
		VALUES ($1,$2,$3,'2020-02-10','2020-02-15',NULL,15,'Paid') RETURNING id`,
		client, cand, am)
	plDue := sqlInsertID(t, e, `INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, start_date, ral, fee_percentage, role)
		VALUES ($1,$2,$3,'2020-03-10','2020-03-15',NULL,15,'Due') RETURNING id`,
		client, cand, am)
	plUnknownStart := sqlInsertID(t, e, `INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, start_date, ral, fee_percentage, role)
		VALUES ($1,$2,$3,'2020-04-10',NULL,NULL,15,'Unknown start') RETURNING id`,
		client, cand, am)
	issuedInv := sqlInsertID(t, e, `INSERT INTO invoices
		(client_id, kind, status, missing, calculated_at, updated_at)
		VALUES ($1,'placement','issued','[]'::jsonb,NULL,'2020-01-01T00:00:00Z') RETURNING id`, client)
	paidInv := sqlInsertID(t, e, `INSERT INTO invoices
		(client_id, kind, status, missing, calculated_at, updated_at)
		VALUES ($1,'placement','paid','[]'::jsonb,NULL,'2020-01-01T00:00:00Z') RETURNING id`, client)
	sqlExec(t, e, `INSERT INTO invoice_charges (invoice_id, placement_id, source, description, amount)
		VALUES ($1,$2,'placement','Success fee',NULL)`, issuedInv, plIssued)
	sqlExec(t, e, `INSERT INTO invoice_charges (invoice_id, placement_id, source, description, amount)
		VALUES ($1,$2,'placement','Success fee',NULL)`, paidInv, plPaid)

	st, run := e.do(t, "POST", "/billing-runs", "")
	if st != 202 {
		t.Fatalf("start %d %v", st, run)
	}
	done := waitBillingRun(t, e, run["id"].(string), "completed")
	cs := countsOf(t, done)
	if cs["created"] != 1 || cs["blocked"] != 1 || cs["ready_for_review"] != 0 {
		t.Fatalf("counts = %v", cs)
	}
	for _, id := range []string{issuedInv, paidInv} {
		var status string
		var missing, calc, updated string
		if err := e.db.SQL.QueryRow(`SELECT status::text, missing::text, COALESCE(calculated_at::text,''),
			updated_at::text FROM invoices WHERE id = $1`, id).Scan(&status, &missing, &calc, &updated); err != nil {
			t.Fatal(err)
		}
		wantStatus := "issued"
		if id == paidInv {
			wantStatus = "paid"
		}
		if status != wantStatus || missing != "[]" || calc != "" || updated != "2020-01-01 00:00:00+00" {
			t.Fatalf("invoice %s touched: status=%s missing=%s calc=%q updated=%s",
				id, status, missing, calc, updated)
		}
	}
	// The due placement and the one with an unknown start date are on the new open invoice.
	for name, id := range map[string]string{"due": plDue, "unknown start": plUnknownStart} {
		var n int
		if err := e.db.SQL.QueryRow(`SELECT count(*) FROM invoice_charges WHERE placement_id = $1`, id).
			Scan(&n); err != nil || n != 1 {
			t.Fatalf("%s placement charges = %d (%v)", name, n, err)
		}
	}
}

func TestBillingRuns_RecalculatesAfterRALChange(t *testing.T) {
	e := setupBillingRunServer(t)
	mkDefaultTemplate(t, e)
	_, c := e.do(t, "POST", "/clients", `{"name":"Acme","fee_percentage":"15"}`)
	client := c["id"].(string)
	if st, m := e.do(t, "PUT", "/clients/"+client+"/rules", `{"rules":[]}`); st != 200 {
		t.Fatalf("rules %d %v", st, m)
	}
	cand := sqlInsertID(t, e, `INSERT INTO candidates (first_name, last_name)
		VALUES ('Ada','Lovelace') RETURNING id`)
	am := sqlInsertID(t, e, `INSERT INTO account_managers (name) VALUES ('Mario') RETURNING id`)
	pl := sqlInsertID(t, e, `INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, start_date, ral, fee_percentage, role)
		VALUES ($1,$2,$3,'2020-01-10','2020-01-15',NULL,15,'Developer') RETURNING id`,
		client, cand, am)

	st, run := e.do(t, "POST", "/billing-runs", "")
	if st != 202 {
		t.Fatalf("start %d %v", st, run)
	}
	done := waitBillingRun(t, e, run["id"].(string), "completed")
	if cs := countsOf(t, done); cs["created"] != 1 || cs["blocked"] != 1 {
		t.Fatalf("first counts = %v", cs)
	}
	var invID string
	if err := e.db.SQL.QueryRow(`SELECT invoice_id FROM invoice_charges WHERE placement_id = $1`, pl).
		Scan(&invID); err != nil {
		t.Fatal(err)
	}
	st, inv := e.do(t, "GET", "/invoices/"+invID, "")
	if st != 200 || inv["status"] != "blocked" || inv["total"] != "0.00" {
		t.Fatalf("invoice before RAL %d %v", st, inv)
	}
	// Fill the RAL on the placement (as the Fill endpoint would write it, but
	// without recalculating the invoice itself).
	sqlExec(t, e, `UPDATE placements SET ral = 35000 WHERE id = $1`, pl)

	st, run2 := e.do(t, "POST", "/billing-runs", "")
	if st != 202 {
		t.Fatalf("second start %d %v", st, run2)
	}
	done2 := waitBillingRun(t, e, run2["id"].(string), "completed")
	c2 := countsOf(t, done2)
	if c2["created"] != 0 || c2["recalculated"] != 1 || c2["unchanged"] != 0 ||
		c2["blocked"] != 0 || c2["ready_for_review"] != 1 {
		t.Fatalf("second counts = %v", c2)
	}
	st, inv = e.do(t, "GET", "/invoices/"+invID, "")
	if st != 200 || inv["status"] != "ready_for_review" || inv["total"] != "5250.00" {
		t.Fatalf("invoice after RAL %d %v", st, inv)
	}
	charge := inv["charges"].([]any)[0].(map[string]any)
	if charge["amount"] != "5250.00" {
		t.Fatalf("charge = %v", charge)
	}

	// Third run changes nothing (idempotent).
	st, run3 := e.do(t, "POST", "/billing-runs", "")
	if st != 202 {
		t.Fatalf("third start %d %v", st, run3)
	}
	done3 := waitBillingRun(t, e, run3["id"].(string), "completed")
	if cs := countsOf(t, done3); cs["recalculated"] != 0 || cs["unchanged"] != 1 || cs["created"] != 0 {
		t.Fatalf("third counts = %v", cs)
	}
}
