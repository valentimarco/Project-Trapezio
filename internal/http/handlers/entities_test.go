package handlers_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gyver/internal/config"
	"gyver/internal/db"
	"gyver/internal/db/dbtest"
	apphttp "gyver/internal/http"
	"gyver/internal/storage"
)

func TestMain(m *testing.M) { dbtest.Main(m) }

type env struct {
	srv   *httptest.Server
	db    *db.DB
	store *storage.Local
}

func setup(t *testing.T) env {
	t.Helper()
	d := dbtest.New(t)
	store := storage.NewLocal(t.TempDir())
	srv := httptest.NewServer(apphttp.NewServer(apphttp.Deps{Config: config.Config{}, DB: d, Store: store}))
	t.Cleanup(srv.Close)
	return env{srv: srv, db: d, store: store}
}

func (e env) do(t *testing.T, method, path, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func errCode(m map[string]any) string {
	if e, ok := m["error"].(map[string]any); ok {
		s, _ := e["code"].(string)
		return s
	}
	return ""
}

func TestClients_BillingConfigDefaultShape(t *testing.T) {
	e := setup(t)
	st, c := e.do(t, "POST", "/clients", `{"name":"Acme","fee_percentage":"15"}`)
	if st != 201 {
		t.Fatalf("create %d %v", st, c)
	}
	id := c["id"].(string)

	// Stored shape: courtesy_emails [], requires_po false, never delivery ""
	// and never a null.
	var raw string
	if err := e.db.SQL.QueryRow(`SELECT billing_config::text FROM clients WHERE id = $1`, id).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	stored := map[string]any{}
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored) != 2 {
		t.Fatalf("stored billing_config = %v", stored)
	}
	if ce, ok := stored["courtesy_emails"].([]any); !ok || len(ce) != 0 {
		t.Fatalf("stored courtesy_emails = %v, want []", stored["courtesy_emails"])
	}
	if stored["requires_po"] != false {
		t.Fatalf("stored requires_po = %v, want false", stored["requires_po"])
	}

	// Returned shape: empty array, no delivery key, no null.
	bc, ok := c["billing_config"].(map[string]any)
	if !ok {
		t.Fatalf("billing_config %v", c["billing_config"])
	}
	if _, ok := bc["delivery"]; ok {
		t.Errorf("delivery present: %v", bc)
	}
	if ce, ok := bc["courtesy_emails"].([]any); !ok || len(ce) != 0 {
		t.Errorf("courtesy_emails = %v, want []", bc["courtesy_emails"])
	}
	if bc["requires_po"] != false {
		t.Errorf("requires_po = %v, want false", bc["requires_po"])
	}

	// An explicit delivery round-trips, and dropping it removes the key again.
	st, c = e.do(t, "PUT", "/clients/"+id, `{"name":"Acme","fee_percentage":"15","billing_config":{"courtesy_emails":["a@b.it"],"delivery":"email","requires_po":true}}`)
	if st != 200 {
		t.Fatalf("put %d %v", st, c)
	}
	raw = ""
	if err := e.db.SQL.QueryRow(`SELECT billing_config::text FROM clients WHERE id = $1`, id).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	stored = map[string]any{}
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		t.Fatal(err)
	}
	if stored["delivery"] != "email" {
		t.Fatalf("stored with delivery = %v", stored)
	}
	if _, c = e.do(t, "PUT", "/clients/"+id, `{"name":"Acme","fee_percentage":"15"}`); c["billing_config"].(map[string]any)["delivery"] != nil {
		t.Fatalf("delivery key kept: %v", c["billing_config"])
	}
}

func TestClients_CRUD(t *testing.T) {
	e := setup(t)
	st, c := e.do(t, "POST", "/clients", `{"name":"Acme","fee_percentage":"15.5","billing_config":{"courtesy_emails":["a@b.it"],"delivery":"email","requires_po":true}}`)
	if st != 201 {
		t.Fatalf("create %d %v", st, c)
	}
	id := c["id"].(string)
	if c["fee_percentage"] != "15.50" {
		t.Fatalf("fee %v", c["fee_percentage"])
	}
	bc := c["billing_config"].(map[string]any)
	if bc["delivery"] != "email" || bc["requires_po"] != true {
		t.Fatalf("billing_config %v", bc)
	}
	if st, g := e.do(t, "GET", "/clients/"+id, ""); st != 200 || g["name"] != "Acme" {
		t.Fatalf("get %d %v", st, g)
	}
	if st, u := e.do(t, "PUT", "/clients/"+id, `{"name":"Acme Srl","fee_percentage":20}`); st != 200 || u["name"] != "Acme Srl" || u["fee_percentage"] != "20.00" {
		t.Fatalf("update %d %v", st, u)
	}
	e.do(t, "POST", "/clients", `{"name":"Other","fee_percentage":"10"}`)
	st, l := e.do(t, "GET", "/clients?q=acme", "")
	if st != 200 || l["total"].(float64) != 1 || len(l["items"].([]any)) != 1 {
		t.Fatalf("list %d %v", st, l)
	}
	if st, l := e.do(t, "GET", "/clients?q=%25", ""); st != 200 || l["total"].(float64) != 0 {
		t.Fatalf("wildcard escape %d %v", st, l)
	}
	if st, _ := e.do(t, "DELETE", "/clients/"+id, ""); st != 204 {
		t.Fatalf("delete %d", st)
	}
	if st, m := e.do(t, "GET", "/clients/"+id, ""); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("get after delete %d %v", st, m)
	}
}

func TestClients_FeePercentageValidation(t *testing.T) {
	e := setup(t)
	for _, f := range []string{`"100.5"`, `"12.345"`, `-1`, `12.345`, `"abc"x`} {
		st, m := e.do(t, "POST", "/clients", fmt.Sprintf(`{"name":"X","fee_percentage":%s}`, f))
		want := 422
		if f == `"abc"x` {
			want = 400
		}
		if st != want {
			t.Errorf("%s: got %d %v", f, st, m)
		}
	}
	if st, m := e.do(t, "POST", "/clients", `{"name":"X"}`); st != 422 {
		t.Errorf("missing fee: %d %v", st, m)
	}
	if st, m := e.do(t, "POST", "/clients", `{"name":"X","fee_percentage":"1","billing_config":{"courtesy_emails":["nope"]}}`); st != 422 {
		t.Errorf("bad email: %d %v", st, m)
	}
	st, m := e.do(t, "POST", "/clients", `{"name":"X","fee_percentage":"15.5"}`)
	if st != 201 || m["fee_percentage"] != "15.50" {
		t.Errorf("valid: %d %v", st, m)
	}
}

func TestClients_DeleteInUse(t *testing.T) {
	e := setup(t)
	_, c := e.do(t, "POST", "/clients", `{"name":"Acme","fee_percentage":"10"}`)
	_, ca := e.do(t, "POST", "/candidates", `{"first_name":"Ada","last_name":"Lovelace","birth_date":"1990-02-03"}`)
	_, am := e.do(t, "POST", "/account-managers", `{"name":"Mario"}`)
	if ca["birth_date"] != "1990-02-03" {
		t.Fatalf("birth_date %v", ca["birth_date"])
	}
	_, err := e.db.SQL.Exec(`INSERT INTO placements (client_id, candidate_id, account_manager_id, signed_at, fee_percentage)
		VALUES ($1,$2,$3,'2026-01-01',10)`, c["id"], ca["id"], am["id"])
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/clients/" + c["id"].(string), "/candidates/" + ca["id"].(string), "/account-managers/" + am["id"].(string)} {
		if st, m := e.do(t, "DELETE", p, ""); st != 409 || errCode(m) != "in_use" {
			t.Errorf("%s: %d %v", p, st, m)
		}
	}
}

func TestAccountManagers_EmailLowercased(t *testing.T) {
	e := setup(t)
	st, m := e.do(t, "POST", "/account-managers", `{"name":"Rossi","email":"Rossi@X.it"}`)
	if st != 201 || m["email"] != "rossi@x.it" {
		t.Fatalf("%d %v", st, m)
	}
	if st, m := e.do(t, "POST", "/account-managers", `{"name":"Rossi2","email":"ROSSI@x.it"}`); st != 409 || errCode(m) != "duplicate" {
		t.Fatalf("%d %v", st, m)
	}
}

func TestList_Pagination(t *testing.T) {
	e := setup(t)
	if _, err := e.db.SQL.Exec(`INSERT INTO clients (name, fee_percentage) SELECT 'c' || lpad(i::text, 3, '0'), 10 FROM generate_series(1,60) i`); err != nil {
		t.Fatal(err)
	}
	_, l := e.do(t, "GET", "/clients?limit=50", "")
	if len(l["items"].([]any)) != 50 || l["total"].(float64) != 60 {
		t.Fatalf("page1 %v", l["total"])
	}
	_, l = e.do(t, "GET", "/clients?offset=50", "")
	if len(l["items"].([]any)) != 10 {
		t.Fatalf("page2 %d", len(l["items"].([]any)))
	}
	if st, _ := e.do(t, "GET", "/clients?limit=x", ""); st != 400 {
		t.Fatalf("bad limit %d", st)
	}
}
