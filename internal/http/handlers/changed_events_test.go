package handlers_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"gyver/internal/billing"
	"gyver/internal/config"
	"gyver/internal/db/dbtest"
	"gyver/internal/events"
	apphttp "gyver/internal/http"
	"gyver/internal/storage"
)

type hubEnv struct {
	env
	hub *events.Hub
}

func setupWithHub(t *testing.T) hubEnv {
	t.Helper()
	d := dbtest.New(t)
	store := storage.NewLocal(t.TempDir())
	hub := events.NewHub(d)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = hub.Run(ctx) }()
	select {
	case <-hub.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("hub not ready")
	}
	srv := httptest.NewServer(apphttp.NewServer(apphttp.Deps{
		Config: config.Config{}, DB: d, Hub: hub, Store: store,
	}))
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
		cancel()
		<-done
	})
	return hubEnv{env: env{srv: srv, db: d, store: store}, hub: hub}
}

type changed struct {
	Resource string   `json:"resource"`
	IDs      []string `json:"ids"`
}

func collectChanged(t *testing.T, ch <-chan events.Event, want int) []changed {
	t.Helper()
	out := make([]changed, 0, want)
	deadline := time.After(3 * time.Second)
	for len(out) < want {
		select {
		case ev := <-ch:
			if ev.Kind != events.KindChanged {
				continue
			}
			if ev.ID != "" {
				t.Fatalf("changed event has an id: %+v", ev)
			}
			var c changed
			if err := json.Unmarshal(ev.Data, &c); err != nil {
				t.Fatalf("changed data %s: %v", ev.Data, err)
			}
			out = append(out, c)
		case <-deadline:
			t.Fatalf("got %d changed events %v, want %d", len(out), out, want)
		}
	}
	return out
}

func TestChangedEvents_InvoiceMutationsNotReplayed(t *testing.T) {
	he := setupWithHub(t)
	// Seed without HTTP so no earlier changed events race the subscription.
	sqlInsertID(t, he.env, `INSERT INTO invoice_templates (name, body_html, is_default)
		VALUES ('T','<p>x</p>',true) RETURNING id`)
	_, c := he.do(t, "POST", "/clients", `{"name":"Acme","fee_percentage":"15"}`)
	client := c["id"].(string)
	sqlExec(t, he.env, `INSERT INTO client_rule_sets (client_id, rules, updated_at)
		VALUES ($1,'[]'::jsonb,now())`, client)

	ch, unsub := he.hub.Subscribe()
	defer unsub()
	st, inv := he.do(t, "POST", "/invoices", `{"client_id":"`+client+`"}`)
	if st != 201 {
		t.Fatalf("create invoice %d %v", st, inv)
	}
	invID := inv["id"].(string)
	got := collectChanged(t, ch, 2)
	if got[0].Resource != "invoices" || len(got[0].IDs) != 1 || got[0].IDs[0] != invID {
		t.Fatalf("first changed = %+v, want invoices [%s]", got[0], invID)
	}
	if got[1].Resource != "dashboard" || len(got[1].IDs) != 0 {
		t.Fatalf("second changed = %+v, want dashboard without ids", got[1])
	}

	// A changed event is transient: no stored notification and a fresh SSE
	// connection replayed nothing.
	var stored int
	if err := he.db.SQL.QueryRow(`SELECT count(*) FROM notifications`).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("notifications = %d (%v), want 0", stored, err)
	}
	replay, err := events.Since(context.Background(), he.db, nil)
	if err != nil || len(replay) != 0 {
		t.Fatalf("Since = %v (%v), want none", replay, err)
	}
}

func TestChangedEvents_RulesSaveAndTemplate(t *testing.T) {
	he := setupWithHub(t)
	sqlInsertID(t, he.env, `INSERT INTO invoice_templates (name, body_html, is_default)
		VALUES ('T','<p>x</p>',true) RETURNING id`)
	_, c := he.do(t, "POST", "/clients", `{"name":"Acme","fee_percentage":"15"}`)
	client := c["id"].(string)
	invID := sqlInsertID(t, he.env, `INSERT INTO invoices (client_id, kind, status)
		VALUES ($1,'manual','blocked') RETURNING id`, client)

	ch, unsub := he.hub.Subscribe()
	defer unsub()
	if st, m := he.do(t, "PUT", "/clients/"+client+"/rules", `{"rules":[]}`); st != 200 {
		t.Fatalf("rules %d %v", st, m)
	}
	got := collectChanged(t, ch, 3)
	byRes := map[string]changed{}
	for _, c := range got {
		byRes[c.Resource] = c
	}
	if byRes["clients"].Resource != "clients" || len(byRes["clients"].IDs) != 1 || byRes["clients"].IDs[0] != client {
		t.Fatalf("clients event = %+v", byRes["clients"])
	}
	if byRes["invoices"].Resource != "invoices" || len(byRes["invoices"].IDs) != 1 || byRes["invoices"].IDs[0] != invID {
		t.Fatalf("invoices event = %+v", byRes["invoices"])
	}
	if _, ok := byRes["dashboard"]; !ok {
		t.Fatalf("missing dashboard event in %v", got)
	}

	// Template create/update/delete announce templates.
	st, t2 := he.do(t, "POST", "/invoice-templates",
		`{"name":"Spare","body_html":"<p>s</p>","fields":[]}`)
	if st != 201 {
		t.Fatalf("spare template %d %v", st, t2)
	}
	t2ID := t2["id"].(string)
	if got := collectChanged(t, ch, 1); got[0].Resource != "templates" || len(got[0].IDs) != 1 || got[0].IDs[0] != t2ID {
		t.Fatalf("template create event = %+v", got)
	}
	if st, m := he.do(t, "PUT", "/invoice-templates/"+t2ID,
		`{"name":"Spare 2","body_html":"<p>s</p>","fields":[]}`); st != 200 {
		t.Fatalf("update template %d %v", st, m)
	}
	if got := collectChanged(t, ch, 1); got[0].Resource != "templates" || got[0].IDs[0] != t2ID {
		t.Fatalf("template update event = %+v", got)
	}
	if st, m := he.do(t, "DELETE", "/invoice-templates/"+t2ID, ""); st != 204 {
		t.Fatalf("delete template %d %v", st, m)
	}
	if got := collectChanged(t, ch, 1); got[0].Resource != "templates" || got[0].IDs[0] != t2ID {
		t.Fatalf("template delete event = %+v", got)
	}
}

func TestChangedEvents_BillingRunCompletion(t *testing.T) {
	he := setupWithHub(t)
	sqlInsertID(t, he.env, `INSERT INTO invoice_templates (name, body_html, is_default)
		VALUES ('T','<p>x</p>',true) RETURNING id`)
	_, c := he.do(t, "POST", "/clients", `{"name":"Acme","fee_percentage":"15"}`)
	client := c["id"].(string)
	sqlExec(t, he.env, `INSERT INTO client_rule_sets (client_id, rules, updated_at)
		VALUES ($1,'[]'::jsonb,now())`, client)
	cand := sqlInsertID(t, he.env, `INSERT INTO candidates (first_name, last_name)
		VALUES ('Ada','Lovelace') RETURNING id`)
	am := sqlInsertID(t, he.env, `INSERT INTO account_managers (name) VALUES ('Mario') RETURNING id`)
	sqlExec(t, he.env, `INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, start_date, ral, fee_percentage, role)
		VALUES ($1,$2,$3,'2020-01-10','2020-01-15',10000,15,'Developer')`, client, cand, am)
	runID := sqlInsertID(t, he.env, `INSERT INTO billing_runs (trigger, status)
		VALUES ('manual','queued') RETURNING id`)

	ch, unsub := he.hub.Subscribe()
	defer unsub()
	if err := billing.Run(context.Background(), he.db, uuid.MustParse(runID)); err != nil {
		t.Fatalf("billing run: %v", err)
	}
	deadline := time.After(3 * time.Second)
	resources := map[string]changed{}
	for len(resources) < 3 {
		select {
		case ev := <-ch:
			if ev.Kind != events.KindChanged {
				continue
			}
			var c changed
			if err := json.Unmarshal(ev.Data, &c); err != nil {
				t.Fatal(err)
			}
			resources[c.Resource] = c
		case <-deadline:
			t.Fatalf("changed events = %v, want invoices/dashboard/billing_runs", resources)
		}
	}
	var createdInv string
	if err := he.db.SQL.QueryRow(`SELECT id::text FROM invoices LIMIT 1`).Scan(&createdInv); err != nil {
		t.Fatal(err)
	}
	if inv := resources["invoices"]; len(inv.IDs) != 1 || inv.IDs[0] != createdInv {
		t.Fatalf("invoices changed = %+v, want [%s]", inv, createdInv)
	}
	if _, ok := resources["dashboard"]; !ok {
		t.Fatalf("missing dashboard event: %v", resources)
	}
	if br := resources["billing_runs"]; len(br.IDs) != 1 || br.IDs[0] != runID {
		t.Fatalf("billing_runs changed = %+v, want [%s]", br, runID)
	}
}
