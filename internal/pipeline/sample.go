// The one sampling pass over a whole sheet (design doc, Stage 1 step 4): row
// and fill counts, the head rows, whole rows spread across the sheet by
// reservoir sampling, and up to five distinct values per column. Memory stays
// bounded by the sample sizes (plus the capped per-column distinct sets), not
// by the row count.
package pipeline

import (
	"context"
	"fmt"

	"math/rand/v2"

	"gyver/internal/pipeline/reader"
)

var (
	SampleHeadRows = Defaults().SampleHeadRows // raw rows kept as they are, title rows included
	DetectRows     = Defaults().DetectRows     // rows scanned for the header row
	// Reservoir size: 20 whole rows, or 10 on sheets with more than
	// WideColumnCount non-empty columns.
	SampleRows      = Defaults().SampleRows
	SampleRowsWide  = Defaults().SampleRowsWide
	WideColumnCount = Defaults().WideColumnCount
	// Distinct values kept per column, and the cap on how many distinct
	// values a column's seen-set may grow to (keeps memory bounded on
	// unique-value columns; beyond the cap the kept values come from the
	// values seen first).
	DistinctPerColumn = Defaults().DistinctPerColumn
	DistinctSeenCap   = Defaults().DistinctSeenCap
	// RowsBetweenHeartbeats is how often the pass beats the import's
	// updated_at so the watchdog never mistakes a healthy long profile for a
	// dead one.
	RowsBetweenHeartbeats = Defaults().RowsBetweenHeartbeats
)

// SampledRow is one whole row kept from the middle of the sheet.
type SampledRow struct {
	RowNumber int      `json:"row_number"`
	Values    []string `json:"values"`
}

// Result is what one sampling pass collects for one sheet.
type Result struct {
	// RowCount is the number of data rows: the rows after the detected
	// header row (0 when no header row was found).
	RowCount int `json:"row_count"`
	// Fill[i] counts the data rows whose column i holds a non-empty value.
	// It is indexed by the raw column position, empty tail columns included.
	Fill []int `json:"fill"`
	// Head holds the first SampleHeadRows raw rows, title rows included.
	Head [][]string `json:"head"`
	// Header is the detected header row's values (nil when none was found).
	Header []string `json:"header,omitempty"`
	// HeaderRow is the 0-based index of the header row, or -1 when the
	// heuristic found none within the detection window.
	HeaderRow int `json:"header_row"`
	// Rows holds the reservoir-sampled whole data rows.
	Rows []SampledRow `json:"rows"`
	// Distinct[i] holds up to five distinct non-empty values of column i.
	Distinct [][]string `json:"distinct"`
	// Columns is the widest raw row length seen: the sheet's column count.
	Columns int `json:"columns"`
	// AnyContent reports whether any row the pass saw (the detection
	// window's buffered rows and the data rows) holds a non-empty cell.
	// When no header row was detected this is the "the sheet has something
	// in it" signal that decides between a genuine empty sheet (skipped in
	// code) and a sheet the heuristic missed (sent to the LLM).
	AnyContent bool `json:"-"`
}

// SampleHeartbeat beats the import's updated_at during long passes.
type SampleHeartbeat func(ctx context.Context) error

// Pass streams rows to the end of the sheet and collects the sample, with the
// header row detected by the heuristic. seed is the file hash's first 8
// bytes: the same file always yields the same sample.
//
// The rows iterator is consumed but not closed — the caller owns it and must
// call Close (Pass has honoured the reader contract by calling Values once
// after Next returned false).
func Pass(ctx context.Context, rows reader.Rows, seed uint64, heartbeat SampleHeartbeat) (Result, error) {
	return pass(ctx, rows, seed, heartbeat, -1)
}

// PassWithHeader is Pass with the header row forced to the given 0-based
// index (the LLM's proposal re-driving the pass, design step 7's "the LLM can
// override it"). The index must fall inside the detection window (the first
// DetectRows rows), which is all the LLM ever saw; anything else is an error.
func PassWithHeader(ctx context.Context, rows reader.Rows, seed uint64, heartbeat SampleHeartbeat, headerRow int) (Result, error) {
	if headerRow < 0 {
		return Result{}, fmt.Errorf("sample: forced header row %d must be >= 0", headerRow)
	}
	return pass(ctx, rows, seed, heartbeat, headerRow)
}

func pass(ctx context.Context, rows reader.Rows, seed uint64, heartbeat SampleHeartbeat, forcedHeaderRow int) (Result, error) {
	res := Result{HeaderRow: -1}
	rng := rand.New(rand.NewPCG(seed, seed))
	k := SampleRows

	// Per-column distinct bookkeeping: the kept values, the seen-set
	// (capped), and how many distinct values it has seen (the reservoir
	// denominator). The seen-set maps are keyed by cell value — an open,
	// data-driven key set — and are scoped to this one profiling pass.
	var kept [][]string
	var seenSet []map[string]int
	var seenCount []int

	beat := func(n int) error {
		if heartbeat == nil || n%RowsBetweenHeartbeats != 0 {
			return nil
		}
		return heartbeat(ctx)
	}

	// addColumn room for column indexes the current row reaches.
	ensureColumns := func(n int) {
		for len(res.Fill) < n {
			res.Fill = append(res.Fill, 0)
			kept = append(kept, nil)
			seenSet = append(seenSet, map[string]int{})
			seenCount = append(seenCount, 0)
		}
	}

	var samples []SampledRow
	var bufCount int // rows consumed in phase 1 (head + title window)

	// anyContent marks the sheet as holding data: any non-empty cell in any
	// row the pass saw (detection window or data rows).
	anyContent := func(vals []string) {
		if res.AnyContent {
			return
		}
		for _, v := range vals {
			if v != "" {
				res.AnyContent = true
				return
			}
		}
	}

	addData := func(vals []string, rowNumber int) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		res.RowCount++
		res.Columns = max(res.Columns, len(vals))
		ensureColumns(len(vals))
		anyContent(vals)

		for i, v := range vals {
			if v == "" {
				continue
			}
			res.Fill[i]++
			if seenCount[i] >= DistinctSeenCap {
				continue // seen-set capped: memory stays bounded
			}
			if _, ok := seenSet[i][v]; !ok {
				seenSet[i][v] = seenCount[i]
				seenCount[i]++
				if len(kept[i]) < DistinctPerColumn {
					kept[i] = append(kept[i], v)
				} else if j := rng.IntN(seenCount[i]); j < DistinctPerColumn {
					kept[i][j] = v
				}
			}
		}

		// Whole-row reservoir (Algorithm R). On a very wide sheet the
		// reservoir shrinks as soon as more than WideColumnCount columns
		// have data (fill counts only grow, so the decision is monotone;
		// once shrunk, the check is skipped for good).
		if k == SampleRows && len(res.Fill) > WideColumnCount {
			nonEmpty := 0
			for _, f := range res.Fill {
				if f > 0 {
					nonEmpty++
				}
			}
			if nonEmpty > WideColumnCount {
				k = SampleRowsWide
				perm := rng.Perm(len(samples))
				picked := make([]SampledRow, 0, k)
				for _, p := range perm[:k] {
					picked = append(picked, samples[p])
				}
				samples = picked
			}
		}
		if len(samples) < k {
			samples = append(samples, SampledRow{RowNumber: rowNumber, Values: vals})
		} else if j := rng.IntN(res.RowCount); j < k {
			samples[j] = SampledRow{RowNumber: rowNumber, Values: vals}
		}
		return beat(res.RowCount)
	}

	// Phase 1: buffer the leading rows until the header row can be decided
	// (a row plus its next three, within the detection window) or the sheet
	// ends.
	var buf [][]string
	for len(buf) < DetectRows {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		if !rows.Next() {
			break
		}
		vals, err := rows.Values()
		if err != nil {
			return Result{}, err
		}
		buf = append(buf, vals)
		if err := beat(len(buf)); err != nil {
			return Result{}, err
		}
	}
	bufCount = len(buf)
	for _, vals := range buf {
		anyContent(vals)
	}
	if forcedHeaderRow >= 0 {
		if forcedHeaderRow >= len(buf) {
			return Result{}, fmt.Errorf(
				"sample: proposed header row %d lies outside the %d scanned rows",
				forcedHeaderRow+1, len(buf))
		}
		res.HeaderRow = forcedHeaderRow
	} else {
		res.HeaderRow = Detect(buf)
	}
	if res.HeaderRow >= 0 {
		res.Header = buf[res.HeaderRow]
	}
	headLen := min(SampleHeadRows, len(buf))
	res.Head = append(res.Head, buf[:headLen]...)

	// Buffered data rows (after the header row, still inside the window).
	// Without a detected header there are no data rows at all: the LLM (or
	// the skip rule) sees the head rows only.
	dataStart := len(buf)
	if res.HeaderRow >= 0 {
		dataStart = res.HeaderRow + 1
	}
	for i := dataStart; i < len(buf); i++ {
		if err := addData(buf[i], i+1); err != nil {
			return Result{}, err
		}
	}

	// Phase 2: stream to the end of the sheet.
	for rows.Next() {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		vals, err := rows.Values()
		if err != nil {
			return Result{}, err
		}
		bufCount++
		if err := addData(vals, bufCount); err != nil {
			return Result{}, err
		}
	}
	// The reader contract: after Next returned false, one Values call
	// reports a mid-file parse error (a clean end reports none).
	if _, err := rows.Values(); err != nil {
		return Result{}, err
	}

	res.Rows = samples
	res.Distinct = kept
	return res, nil
}
