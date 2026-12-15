package handlers_test

import (
	"fmt"
	"testing"
	"time"
)

func TestDashboard_Empty(t *testing.T) {
	e := setup(t)
	st, m := e.do(t, "GET", "/dashboard", "")
	if st != 200 {
		t.Fatalf("dashboard %d %v", st, m)
	}
	if m["imports_needs_action"].(float64) != 0 || m["imports_running"].(float64) != 0 ||
		m["clients_rules_missing"].(float64) != 0 || m["imports_failed_recent"].(float64) != 0 {
		t.Fatalf("empty counters %v", m)
	}
	inv := m["invoices"].(map[string]any)
	for _, k := range []string{"blocked", "ready_for_review", "issued_unpaid", "overdue", "send_failed"} {
		if inv[k].(float64) != 0 {
			t.Errorf("invoice %s = %v, want 0", k, inv[k])
		}
	}
	if inv["unpaid_total"] != "0.00" || inv["overdue_total"] != "0.00" {
		t.Fatalf("empty totals %v", inv)
	}
	last, ok := m["last_billing_run"]
	if !ok || last != nil {
		t.Fatalf("last_billing_run = %v (present=%v), want null", last, ok)
	}
}

func TestDashboard_SeededCountsAndSums(t *testing.T) {
	e := setup(t)

	_, c1 := e.do(t, "POST", "/clients", `{"name":"Alpha","fee_percentage":"15"}`)
	client := c1["id"].(string)
	if st, m := e.do(t, "PUT", "/clients/"+client+"/rules", `{"rules":[]}`); st != 200 {
		t.Fatalf("rules %d %v", st, m)
	}
	e.do(t, "POST", "/clients", `{"name":"Beta","fee_percentage":"10"}`)
	e.do(t, "POST", "/clients", `{"name":"Gamma","fee_percentage":"10"}`)

	importNo := 0
	insertImport := func(status, errText string, finished *time.Time) {
		t.Helper()
		importNo++
		q := `INSERT INTO import_jobs (file_name, file_ext, file_size, upload_id, storage_key, status, error`
		args := []any{fmt.Sprintf("f-%d.xlsx", importNo),
			"xlsx", 1, fmt.Sprintf("up-%d", importNo), "k", status, nil}
		if errText != "" {
			args[6] = errText
		}
		if finished != nil {
			q += `, finished_at) VALUES ($1,$2,$3,$4,$5,$6::import_status,$7,$8)`
			args = append(args, *finished)
		} else {
			q += `) VALUES ($1,$2,$3,$4,$5,$6::import_status,$7)`
		}
		sqlExec(t, e, q, args...)
	}
	now := time.Now()
	old := now.Add(-10 * 24 * time.Hour)
	insertImport("awaiting_review", "", nil)
	insertImport("awaiting_matches", "", nil)
	insertImport("awaiting_commit", "commit failed", nil)
	insertImport("profiling", "", nil)
	insertImport("committing", "", nil)
	insertImport("failed", "boom", &now)
	insertImport("failed", "old", &old)

	amounts := map[string]string{}
	insertInvoice := func(status, due, delivery, amount string) string {
		t.Helper()
		var dueArg any
		if due != "" {
			dueArg = due
		}
		id := sqlInsertID(t, e, `INSERT INTO invoices (client_id, kind, status, due_date, delivery_status)
			VALUES ($1,'manual',$2::invoice_status,$3::date,$4) RETURNING id`,
			client, status, dueArg, delivery)
		sqlExec(t, e, `INSERT INTO invoice_charges (invoice_id, source, description, amount)
			VALUES ($1,'manual','Line',$2::numeric)`, id, amount)
		amounts[id] = amount
		return id
	}
	insertInvoice("blocked", "", "not_sent", "100.00")
	insertInvoice("ready_for_review", "", "not_sent", "200.00")
	insertInvoice("issued", "2020-01-01", "not_sent", "500.25")
	insertInvoice("issued", "2099-01-01", "not_sent", "1200.50")
	insertInvoice("paid", "2020-01-01", "not_sent", "9999.00")
	insertInvoice("paid", "2020-01-01", "failed", "50.00")

	oldRun := sqlInsertID(t, e, `INSERT INTO billing_runs (trigger, status, created_at)
		VALUES ('manual','completed', now() - interval '1 hour') RETURNING id`)
	newRun := sqlInsertID(t, e, `INSERT INTO billing_runs (trigger, status, counts, created_at)
		VALUES ('import_commit','completed','{"created":2,"recalculated":1,"unchanged":0,"blocked":1,"ready_for_review":1}'::jsonb, now()) RETURNING id`)
	_ = oldRun

	st, m := e.do(t, "GET", "/dashboard", "")
	if st != 200 {
		t.Fatalf("dashboard %d %v", st, m)
	}
	check := func(key string, want float64) {
		t.Helper()
		if got, _ := m[key].(float64); got != want {
			t.Errorf("%s = %v, want %v", key, m[key], want)
		}
	}
	check("imports_needs_action", 3)
	check("imports_running", 2)
	check("imports_failed_recent", 2)
	check("clients_rules_missing", 2)

	inv := m["invoices"].(map[string]any)
	checkInv := func(key string, want float64) {
		t.Helper()
		if got, _ := inv[key].(float64); got != want {
			t.Errorf("invoices.%s = %v, want %v", key, inv[key], want)
		}
	}
	checkInv("blocked", 1)
	checkInv("ready_for_review", 1)
	checkInv("issued_unpaid", 2)
	checkInv("overdue", 1)
	checkInv("send_failed", 1)
	if inv["unpaid_total"] != "1700.75" {
		t.Errorf("unpaid_total = %v, want 1700.75", inv["unpaid_total"])
	}
	if inv["overdue_total"] != "500.25" {
		t.Errorf("overdue_total = %v, want 500.25", inv["overdue_total"])
	}

	last, ok := m["last_billing_run"].(map[string]any)
	if !ok {
		t.Fatalf("last_billing_run = %v", m["last_billing_run"])
	}
	if last["id"] != newRun || last["trigger"] != "import_commit" || last["status"] != "completed" {
		t.Fatalf("last_billing_run = %v, want %s", last, newRun)
	}
	counts := last["counts"].(map[string]any)
	if counts["created"].(float64) != 2 || counts["blocked"].(float64) != 1 {
		t.Fatalf("last counts = %v", counts)
	}
}
