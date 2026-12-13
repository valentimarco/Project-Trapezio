// Row re-processing for review step 2: the PATCH row-fix handler rebuilds one
// staged row from its stored parsed data plus the user's patched raw cells,
// re-running exactly the parse → defaults → validate pipeline (and the row
// hash rule) of the process-chunk stage. The validation logic lives only
// here; the handler never duplicates it.
package pipeline

import (
	"crypto/sha256"
	"encoding/json"

	"gyver/internal/pipeline/plan"
)

// Row statuses as stored on staged_rows. skipped is a review-time status the
// PATCH handler sets itself; the three below are what validate computes.
const (
	StatusValid       = statusValid
	StatusNeedsReview = statusNeedsReview
	StatusError       = statusError
)

// Reprocessed is one re-processed row: everything the PATCH row-fix handler
// writes back to staged_rows. Data/Extra are schema-flexible by design, like
// staged_rows itself (plan-target keys plus extra headers).
type Reprocessed struct {
	Data              map[string]any
	Extra             map[string]any
	Issues            []Issue
	Status            string
	PlacementReady    bool
	SubscriptionReady bool
	Hash              []byte
}

// Reprocess rebuilds one staged row from its stored parsed data (base, the
// canonical values staged_rows already holds), its stored extra (baseExtra,
// keyed by header text) and the patched raw cells (patches, keyed by
// plan.Target such as "client.name", or by header text for extra columns).
// It mirrors processRow for one row without the file:
//
//   - a patch replaces its cell entirely: the stored value of that target is
//     dropped first, so an empty patch clears it (an empty cell never becomes
//     a key), and a raw cell that fails to parse leaves the target unset with
//     the parser issue recorded — exactly as in Stage 3;
//   - sheet defaults re-fill targets the patch left empty;
//   - validate recomputes the issues, the status and the readiness flags;
//   - extra is recomputed the same way: extra columns (keyed by their header
//     text) start from the stored extra, a patch replaces that cell, a parse
//     failure keeps the raw text and an empty cell clears the key — exactly
//     as in Stage 3;
//   - the row hash follows the same rule as Stage 3: SHA-256 of the canonical
//     JSON of data.
//
// Patch keys that name no column of the plan are ignored.
func Reprocess(p plan.Sheet, base, baseExtra map[string]any, patches map[string]string) Reprocessed {
	sr := stagedRow{
		Data:   make(map[string]any, len(base)),
		Extra:  make(map[string]any, len(baseExtra)),
		Issues: []Issue{},
	}
	for k, v := range base {
		sr.Data[k] = v
	}
	for k, v := range baseExtra {
		sr.Extra[k] = v
	}

	byTarget := make(map[plan.Target]plan.Column, len(p.Columns))
	byHeader := make(map[string]plan.Column, len(p.Columns))
	for _, c := range p.Columns {
		byTarget[c.Target] = c
		byHeader[c.Header] = c
	}

	rawByTarget := map[plan.Target]string{}
	for key, raw := range patches {
		c, ok := byTarget[plan.Target(key)]
		if !ok {
			// Extra columns are keyed by their header text, not by a target.
			if hc, isExtra := byHeader[key]; isExtra && hc.Target == plan.Extra {
				c = hc
			} else {
				continue // unknown patch key
			}
		}
		if c.Target == plan.Ignore {
			continue
		}
		// The patch replaces the cell: drop what the target (or, for a
		// full_name, both halves) and the extra key hold today.
		switch c.Target {
		case plan.Extra:
			delete(sr.Extra, c.Header)
		case plan.CandidateFullName:
			delete(sr.Data, string(plan.CandidateFirstName))
			delete(sr.Data, string(plan.CandidateLastName))
		default:
			delete(sr.Data, string(c.Target))
		}
		applyColumn(&sr, c, raw, rawByTarget)
	}

	applyDefaults(&sr, p, rawByTarget)
	validate(&sr, p, rawByTarget)

	// Same hash rule as processRow: SHA-256 of the canonical JSON of data
	// (json.Marshal sorts map keys).
	b, err := json.Marshal(sr.Data)
	if err != nil {
		// data holds only strings and string slices; this cannot fail.
		b = []byte("{}")
	}
	h := sha256.Sum256(b)
	return Reprocessed{
		Data:              sr.Data,
		Extra:             sr.Extra,
		Issues:            sr.Issues,
		Status:            sr.Status,
		PlacementReady:    sr.PlacementReady,
		SubscriptionReady: sr.SubscriptionReady,
		Hash:              h[:],
	}
}
