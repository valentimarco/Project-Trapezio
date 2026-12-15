package pipeline_test

import (
	"testing"

	"gyver/internal/billing"
	"gyver/internal/config"
	"gyver/internal/db/dbtest"
	"gyver/internal/jobs"
	"gyver/internal/pipeline"
)

// TestCommit_BillingRunAfterImportSwitch pins the BILLING_RUN_AFTER_IMPORT
// hook in the commit's final transaction: off queues nothing, on queues
// exactly one import_commit run with its River job.
func TestCommit_BillingRunAfterImportSwitch(t *testing.T) {
	for _, on := range []bool{false, true} {
		name := "off"
		if on {
			name = "on"
		}
		t.Run(name, func(t *testing.T) {
			d := dbtest.New(t)
			rc, err := jobs.New(d, jobs.Config{}) // insert-only
			if err != nil {
				t.Fatal(err)
			}
			id := setupImport(t, d, []map[string]any{{
				"client.name": "Alpha", "candidate.first_name": "Mario", "candidate.last_name": "Rossi",
				"account_manager.name": "Rossi", "placement.signed_at": "2026-04-01",
				"placement.fee_percentage": "15",
			}})
			commitsetStatus(t, d, id, "commit_queued")
			deps := pipeline.CommitDeps{
				DB:             d,
				BatchSize:      1000,
				IsFinalAttempt: true,
				Billing: billing.AfterImportTrigger{
					Cfg:   config.Config{BillingRunAfterImport: on},
					DB:    d,
					River: rc,
				},
			}
			if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err != nil {
				t.Fatalf("RunCommit: %v", err)
			}
			if got := commitstatusOf(t, d, id); got != "completed" {
				t.Fatalf("import status = %q, want completed", got)
			}
			var runs int
			if err := d.SQL.QueryRow(`SELECT count(*) FROM billing_runs`).Scan(&runs); err != nil {
				t.Fatal(err)
			}
			var jobsCount int
			if err := d.SQL.QueryRow(`SELECT count(*) FROM river_job WHERE kind = 'billing_run'`).Scan(&jobsCount); err != nil {
				t.Fatal(err)
			}
			if !on {
				if runs != 0 || jobsCount != 0 {
					t.Fatalf("off: runs=%d jobs=%d, want 0/0", runs, jobsCount)
				}
				return
			}
			if runs != 1 || jobsCount != 1 {
				t.Fatalf("on: runs=%d jobs=%d, want 1/1", runs, jobsCount)
			}
			var trigger, status, importJobID, runID, argRunID string
			if err := d.SQL.QueryRow(`SELECT trigger, status, import_job_id::text, id::text
				FROM billing_runs`).Scan(&trigger, &status, &importJobID, &runID); err != nil {
				t.Fatal(err)
			}
			if trigger != "import_commit" || status != "queued" || importJobID != id.String() {
				t.Fatalf("run trigger=%s status=%s import_job_id=%s", trigger, status, importJobID)
			}
			if err := d.SQL.QueryRow(`SELECT args->>'run_id' FROM river_job WHERE kind = 'billing_run'`).
				Scan(&argRunID); err != nil {
				t.Fatal(err)
			}
			if argRunID != runID {
				t.Fatalf("river args run_id = %s, want %s", argRunID, runID)
			}
		})
	}
}
