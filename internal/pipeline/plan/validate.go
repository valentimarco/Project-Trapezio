// Plan validation: cleanup of an LLM- or user-edited plan (out-of-range
// columns, duplicate targets) and the per-entity confirm check that gates
// starting the import.
package plan

import (
	"fmt"
	"strconv"
	"strings"
)

// Validate cleans a sheet plan in place and returns one warning per change:
// columns whose index falls outside the sheet are dropped, and among columns
// sharing a target (other than extra and ignore) only the most confident one
// keeps it, the rest are turned into ignore.
func Validate(s *Sheet, columnCount int) (warnings []string) {
	kept := make([]Column, 0, len(s.Columns))
	for _, c := range s.Columns {
		if c.Index < 0 || c.Index >= columnCount {
			warnings = append(warnings, fmt.Sprintf(
				"column %q (index %d): index out of range (sheet has %d columns), dropped",
				c.Header, c.Index, columnCount))
			continue
		}
		kept = append(kept, c)
	}

	best := make(map[Target]int, len(kept))
	for i := range kept {
		c := &kept[i]
		if c.Target == Extra || c.Target == Ignore {
			continue
		}
		j, ok := best[c.Target]
		if !ok {
			best[c.Target] = i
			continue
		}
		if c.Confidence > kept[j].Confidence {
			warnings = append(warnings, fmt.Sprintf(
				"column %q (index %d): duplicate target %q, demoted in favor of column %q (index %d)",
				kept[j].Header, kept[j].Index, c.Target, c.Header, c.Index))
			kept[j].Target = Ignore
			best[c.Target] = i
		} else {
			warnings = append(warnings, fmt.Sprintf(
				"column %q (index %d): duplicate target %q, demoted in favor of column %q (index %d)",
				c.Header, c.Index, c.Target, kept[j].Header, kept[j].Index))
			c.Target = Ignore
		}
	}

	s.Columns = kept
	return warnings
}

// MapsNothing reports whether a sheet plan maps no column to a catalog field
// (every column ignore or extra) and sets no default — the shape of the empty
// plan a failed LLM call falls back to.
func MapsNothing(s Sheet) bool {
	if len(s.Defaults) > 0 {
		return false
	}
	for _, c := range s.Columns {
		if c.Target != Ignore && c.Target != Extra {
			return false
		}
	}
	return true
}

// ConfirmCheck applies the per-entity fatal rule to every records sheet. A
// records sheet that maps nothing at all is fatal too (see MapsNothing):
// the user maps it or marks it skip, it never imports nothing silently.
// placement fields need a client and a candidate, subscription fields need a
// client, and client fields alone need the client name. A mapped column or a
// sheet-level default satisfies any of these. A records or continuation sheet
// whose header_row is below 1 (unset or zero — an unanchored LLM answer or a
// lost plan edit) is fatal: its data rows could never be read. Continuation
// sheets without a continuation_of and skip sheets without a skip_reason are
// warnings. (Skip sheets may legitimately keep header_row 0: they contribute
// no rows.)
//
// Messages name the sheet; a plan without a name (LLM plans carry none) is
// labelled sheet #<index>.
func ConfirmCheck(sheets []Sheet) (fatal, warnings []string) {
	for i, s := range sheets {
		label := strconv.Quote(s.Name)
		if s.Name == "" {
			label = "#" + strconv.Itoa(i)
		}
		switch s.Role {
		case RoleRecords:
			if s.HeaderRow < 1 {
				fatal = append(fatal, fmt.Sprintf(
					"sheet %s: header_row %d, want the 1-based row of the header line", label, s.HeaderRow))
			}
			if MapsNothing(s) {
				fatal = append(fatal, fmt.Sprintf(
					"sheet %s: maps no column, so it would import nothing (the LLM may have failed on it): map its columns or set role skip", label))
				continue
			}
			mapped := make(map[Target]bool, len(s.Columns))
			for _, c := range s.Columns {
				mapped[c.Target] = true
			}
			defaulted := func(t Target) bool {
				_, ok := s.Defaults[t]
				return ok
			}
			satisfied := func(t Target) bool { return mapped[t] || defaulted(t) }

			clientOK := satisfied(ClientName)
			candidateOK := satisfied(CandidateFullName) ||
				(satisfied(CandidateFirstName) && satisfied(CandidateLastName))

			mappedOr := func(prefix string) bool {
				for _, t := range AllTargets() {
					if t == Ignore || t == Extra {
						continue
					}
					if strings.HasPrefix(string(t), prefix) && (mapped[t] || defaulted(t)) {
						return true
					}
				}
				return false
			}
			hasPlacement := mappedOr("placement.")
			hasSubscription := mappedOr("subscription.")
			hasClientFields := mappedOr("client.")

			if hasPlacement && !clientOK {
				fatal = append(fatal, fmt.Sprintf(
					"sheet %s: placement fields mapped but no client identity (no column or default)", label))
			}
			if hasPlacement && !candidateOK {
				fatal = append(fatal, fmt.Sprintf(
					"sheet %s: placement fields mapped but no candidate identity (no column or default)", label))
			}
			if hasSubscription && !clientOK {
				fatal = append(fatal, fmt.Sprintf(
					"sheet %s: subscription fields mapped but no client identity (no column or default)", label))
			}
			if hasClientFields && !clientOK {
				fatal = append(fatal, fmt.Sprintf(
					"sheet %s: client fields mapped but no client identity (no column or default)", label))
			}
		case RoleContinuation:
			if s.HeaderRow < 1 {
				fatal = append(fatal, fmt.Sprintf(
					"sheet %s: header_row %d, want the 1-based row of the header line", label, s.HeaderRow))
			}
			if s.ContinuationOf == nil || *s.ContinuationOf == "" {
				warnings = append(warnings, fmt.Sprintf(
					"sheet %s: role is continuation but no continuation_of is set", label))
			}
		case RoleSkip:
			if s.SkipReason == nil || *s.SkipReason == "" {
				warnings = append(warnings, fmt.Sprintf(
					"sheet %s: role is skip but no skip_reason is set", label))
			}
		}
	}
	return fatal, warnings
}
