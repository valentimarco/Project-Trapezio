// Rules of the diff stage: the in-scope fields per entity (the design's
// "Stage 4b" scope paragraph) and the post-commit check that turns a record's
// values-after-commit into a blocked_reason.
package pipeline

import (
	"fmt"

	"github.com/shopspring/decimal"
)

// Record-level in-scope fields, keyed exactly like the staged_rows data keys
// (the plan targets). These fields live on the record's merged data, so a
// conflict on them is owned by the record (record_seq). signed_at and
// started_at never conflict (they are part of the natural key) but are part
// of the expected snapshots and of the check's NOT NULL rules.
const (
	fPlacementStart = "placement.start_date"
	fPlacementEnd   = "placement.end_date"
	fPlacementRAL   = "placement.ral"
	fPlacementFee   = "placement.fee_percentage"
	fSubAmount      = "subscription.amount"
	fSubRenewDay    = "subscription.renewal_day"
	fSubCancelled   = "subscription.cancelled_at"

	// The account manager reference is merged like a field: its conflict
	// options are import_matches ids and the pick sets
	// import_records.account_manager_match_id.
	fAccountManager = "account_manager"
)

// placementFields are the placement record fields a within_file or db_vs_file
// conflict can exist on (signed_at never conflicts: it is the natural key).
var placementFields = []string{fPlacementStart, fPlacementEnd, fPlacementRAL, fPlacementFee}

// subscriptionFields are the subscription record fields a conflict can exist
// on (started_at never conflicts).
var subscriptionFields = []string{fSubAmount, fSubRenewDay, fSubCancelled}

// Match-owned in-scope fields: conflicts on them are owned by the match
// (import_match_id) because several records share one entity. akey is the
// import_matches.attributes key (resolve's short names), cfield the conflict
// field name. A linked client's fee_percentage is NEVER applied or conflicted
// (the per-row percentage goes onto the placement); it is merged into
// attributes as information only.
type matchField struct {
	Entity string // client | candidate | account_manager
	AKey   string // attributes key
	CField string // conflict field name
}

var matchFields = []matchField{
	{Entity: "client", AKey: "fee_percentage", CField: "client.fee_percentage"},
	{Entity: "client", AKey: "courtesy_emails", CField: "client.courtesy_emails"},
	{Entity: "client", AKey: "requires_po", CField: "client.requires_po"},
	{Entity: "candidate", AKey: "birth_date", CField: "candidate.birth_date"},
	{Entity: "candidate", AKey: "nationality", CField: "candidate.nationality"},
	{Entity: "candidate", AKey: "main_role", CField: "candidate.main_role"},
	{Entity: "account_manager", AKey: "email", CField: "account_manager.email"},
	// Names: the user picks the spelling (within_file: the most frequent one
	// pre-selected; db_vs_file: a linked entity stored under another spelling,
	// take_file renames it). A candidate's name is its first_name/last_name
	// pair, valued as the canonical JSON text of the two.
	{Entity: "client", AKey: "name", CField: "client.name"},
	{Entity: "candidate", AKey: "first_name+last_name", CField: "candidate.name"},
	{Entity: "account_manager", AKey: "name", CField: "account_manager.name"},
}

// requiredPlacement lists the NOT NULL placement columns the check verifies,
// with the blocked_reason code each missing one gets.
var requiredPlacement = []struct{ Field, Code, Label string }{
	{"client_id", "client_missing", "client"},
	{"candidate_id", "candidate_missing", "candidate"},
	{"account_manager_id", "account_manager_missing", "account manager"},
	{"placement.signed_at", "signed_at_missing", "signed date"},
	{fPlacementFee, "fee_percentage_missing", "fee percentage"},
}

// referenceFields are the reference columns of the post-commit values. The
// caller passes the resolved entity id, or the sentinel "create" when the
// match is a create match (commit step C1 fills the id): both count as
// resolved.
var referenceFields = []string{"client_id", "candidate_id", "account_manager_id"}

// createRef is the sentinel value a resolved-by-creation reference carries in
// the after map.
const createRef = "create"

// dbMarker is the suffix appended to an after-map key to mark that the value
// came from the database (a fill), not from the file. Check uses it for the
// blocked_reason wording; the value under the plain key is unaffected.
const dbMarker = "@db"

// Check runs the entity's rules against the values a record will have after
// the commit — the file values, the database values where the file is empty,
// and each conflict's current decision — and returns the blocked_reason, ""
// when nothing blocks the record.
//
// after maps field name to the canonical value: dates as ISO, decimals as
// decimal strings, booleans as "true"/"false". An empty or missing value is a
// NULL. Reference fields (client_id, candidate_id, account_manager_id) carry
// the resolved id, or "create" when a create match will fill them in (a
// reference to a create match counts as resolved).
//
// Provenance: a value taken from the database (a fill or a keep_db decision)
// may be marked by setting the extra key <field>"@db" to a non-empty value;
// the blocked_reason then says "(database)" instead of "(file)".
//
// kind is "placement" or "subscription".
func Check(after map[string]string, kind string) string {
	at := func(field string) (string, bool) {
		v := after[field]
		return v, v != ""
	}
	// source is the provenance suffix of a field's value.
	source := func(field string) string {
		if after[field+dbMarker] != "" {
			return "database"
		}
		return "file"
	}

	switch kind {
	case "placement":
		for _, req := range requiredPlacement {
			if _, ok := at(req.Field); !ok {
				return fmt.Sprintf("%s: the %s is missing: the file does not name it and the database has none",
					req.Code, req.Label)
			}
		}
		start, startOK := at(fPlacementStart)
		end, endOK := at(fPlacementEnd)
		if startOK && endOK && end < start {
			return fmt.Sprintf("end_before_start: start %s > end %s (%s)", start, end, source(fPlacementEnd))
		}
	case "subscription":
		if _, ok := at("client_id"); !ok {
			return "client_missing: the client is missing: the file does not name it and the database has none"
		}
		if _, ok := at(fSubAmount); !ok {
			return "amount_missing: the amount is missing: the file does not name it and the database has none"
		}
		day, ok := at(fSubRenewDay)
		if !ok {
			return "renewal_day_missing: the renewal day is missing: the file does not name it and the database has none"
		}
		if d, err := decimal.NewFromString(day); err != nil || !d.IsInteger() ||
			d.IntPart() < 1 || d.IntPart() > 28 {
			return "renewal_day_out_of_range: renewal day " + day + " is outside 1..28"
		}
	default:
		return "unknown_entity: unknown record kind " + kind
	}
	return ""
}
