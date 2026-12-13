package parse_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"gyver/internal/pipeline/parse"
	"gyver/internal/pipeline/plan"
)

func noIssue(t *testing.T, iss *parse.Issue) {
	t.Helper()
	if iss != nil {
		t.Fatalf("unexpected issue: %+v", iss)
	}
}

func wantIssue(t *testing.T, iss *parse.Issue, code string) {
	t.Helper()
	if iss == nil {
		t.Fatalf("expected issue %q, got nil", code)
	}
	if iss.Code != code {
		t.Fatalf("issue code = %q, want %q", iss.Code, code)
	}
}

func wantDecimal(t *testing.T, v parse.Value, want string) {
	t.Helper()
	d, ok := v.(decimal.Decimal)
	if !ok {
		t.Fatalf("expected decimal.Decimal, got %T (%v)", v, v)
	}
	if got := d.StringFixed(2); got != want {
		t.Fatalf("decimal = %s, want %s", got, want)
	}
}

func wantInt(t *testing.T, v parse.Value, want int64) {
	t.Helper()
	i, ok := v.(int64)
	if !ok {
		t.Fatalf("expected int64, got %T (%v)", v, v)
	}
	if i != want {
		t.Fatalf("int = %d, want %d", i, want)
	}
}

func wantString(t *testing.T, v parse.Value, want string) {
	t.Helper()
	s, ok := v.(string)
	if !ok {
		t.Fatalf("expected string, got %T (%v)", v, v)
	}
	if s != want {
		t.Fatalf("string = %q, want %q", s, want)
	}
}

func wantTime(t *testing.T, v parse.Value, want time.Time) {
	t.Helper()
	got, ok := v.(time.Time)
	if !ok {
		t.Fatalf("expected time.Time, got %T (%v)", v, v)
	}
	if !got.Equal(want) {
		t.Fatalf("time = %s, want %s", got, want)
	}
}

func TestMoney(t *testing.T) {
	t.Run("it locale thousands and decimal", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserMoney, map[string]any{"locale": "it"}, "€ 35.000,00")
		noIssue(t, iss)
		wantDecimal(t, v, "35000.00")
	})
	t.Run("default locale is it", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserMoney, nil, "35.000")
		noIssue(t, iss)
		wantDecimal(t, v, "35000.00")
	})
	t.Run("k suffix", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserMoney, nil, "35k")
		noIssue(t, iss)
		wantDecimal(t, v, "35000.00")
		v, iss = parse.Run(plan.ParserMoney, nil, "35K")
		noIssue(t, iss)
		wantDecimal(t, v, "35000.00")
	})
	t.Run("en locale decimal point", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserMoney, map[string]any{"locale": "en"}, "35000.5")
		noIssue(t, iss)
		wantDecimal(t, v, "35000.50")
	})
	t.Run("plain number", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserMoney, nil, "35000")
		noIssue(t, iss)
		wantDecimal(t, v, "35000.00")
	})
	t.Run("negative is out_of_range", func(t *testing.T) {
		_, iss := parse.Run(plan.ParserMoney, nil, "-1")
		wantIssue(t, iss, "out_of_range")
	})
	t.Run("garbage is unparseable", func(t *testing.T) {
		_, iss := parse.Run(plan.ParserMoney, nil, "abc")
		wantIssue(t, iss, "unparseable")
	})
}

func TestPercent(t *testing.T) {
	t.Run("fraction scale", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserPercent, map[string]any{"scale": "fraction"}, "0.2")
		noIssue(t, iss)
		wantDecimal(t, v, "20.00")
	})
	t.Run("whole scale", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserPercent, map[string]any{"scale": "whole"}, "20")
		noIssue(t, iss)
		wantDecimal(t, v, "20.00")
	})
	t.Run("explicit percent sign under fraction", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserPercent, map[string]any{"scale": "fraction"}, "20%")
		noIssue(t, iss)
		wantDecimal(t, v, "20.00")
	})
	t.Run("explicit percent sign under whole", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserPercent, map[string]any{"scale": "whole"}, "20%")
		noIssue(t, iss)
		wantDecimal(t, v, "20.00")
	})
	t.Run("above 100 is out_of_range", func(t *testing.T) {
		_, iss := parse.Run(plan.ParserPercent, map[string]any{"scale": "whole"}, "120")
		wantIssue(t, iss, "out_of_range")
	})
	t.Run("auto scale parses a fraction", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserPercent, map[string]any{"scale": "auto"}, "0.125")
		noIssue(t, iss)
		wantDecimal(t, v, "12.50")
	})
	t.Run("auto scale parses a typed whole percentage", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserPercent, map[string]any{"scale": "auto"}, "12.5")
		noIssue(t, iss)
		wantDecimal(t, v, "12.50")
	})
	t.Run("auto scale parses a comma decimal with a sign", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserPercent, map[string]any{"scale": "auto"}, "12,5%")
		noIssue(t, iss)
		wantDecimal(t, v, "12.50")
	})
	// The worst.xlsx run: a column mixing 0.155 and 15 with no scale (or one
	// the LLM invented, "100") flagged every typed value out_of_range. A
	// fraction of one never exceeds 1, so a bare number above 1 is a whole
	// percentage under any scale but "whole".
	t.Run("missing, fraction or invented scale reads a mixed column", func(t *testing.T) {
		for _, opts := range []map[string]any{nil, {"scale": "fraction"}, {"scale": "100"}, {"locale": "it"}} {
			for raw, want := range map[string]string{"0.155": "15.50", "15": "15.00", "15.5": "15.50"} {
				v, iss := parse.Run(plan.ParserPercent, opts, raw)
				noIssue(t, iss)
				wantDecimal(t, v, want)
			}
		}
	})
	t.Run("whole scale keeps a small percentage", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserPercent, map[string]any{"scale": "whole"}, "0.5")
		noIssue(t, iss)
		wantDecimal(t, v, "0.50")
	})
	t.Run("garbage is unparseable", func(t *testing.T) {
		_, iss := parse.Run(plan.ParserPercent, nil, "abc")
		wantIssue(t, iss, "unparseable")
	})
}

func TestDate(t *testing.T) {
	t.Run("excel serial", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserDate, map[string]any{"formats": []any{"excel_serial"}}, "45366")
		noIssue(t, iss)
		wantTime(t, v, time.Date(2024, 3, 15, 0, 0, 0, 0, time.UTC))
	})
	t.Run("excel serial 1 is 1900-01-01", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserDate, map[string]any{"formats": []any{"excel_serial"}}, "1")
		noIssue(t, iss)
		wantTime(t, v, time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC))
	})
	t.Run("excel serial 60 is the fake leap day", func(t *testing.T) {
		_, iss := parse.Run(plan.ParserDate, map[string]any{"formats": []any{"excel_serial"}}, "60")
		wantIssue(t, iss, "unparseable")
	})
	t.Run("italian month name with month granularity", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserDate, map[string]any{
			"formats":     []any{"month_name_it yyyy"},
			"granularity": "month",
		}, "Marzo 2026")
		noIssue(t, iss)
		wantTime(t, v, time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	})
	t.Run("mm/yyyy", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserDate, map[string]any{"formats": []any{"mm/yyyy"}}, "03/2026")
		noIssue(t, iss)
		wantTime(t, v, time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	})
	t.Run("dd/mm/yyyy", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserDate, map[string]any{"formats": []any{"dd/mm/yyyy"}}, "15/03/2026")
		noIssue(t, iss)
		wantTime(t, v, time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC))
	})
	t.Run("impossible day is unparseable", func(t *testing.T) {
		_, iss := parse.Run(plan.ParserDate, map[string]any{"formats": []any{"dd/mm/yyyy"}}, "31/02/2026")
		wantIssue(t, iss, "unparseable")
	})
	t.Run("english month name", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserDate, map[string]any{
			"formats":     []any{"month_name_en yyyy"},
			"granularity": "month",
		}, "March 2026")
		noIssue(t, iss)
		wantTime(t, v, time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	})
	t.Run("iso format", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserDate, map[string]any{"formats": []any{"yyyy-mm-dd"}}, "2026-03-15")
		noIssue(t, iss)
		wantTime(t, v, time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC))
	})
	t.Run("month granularity forces day 1", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserDate, map[string]any{
			"formats":     []any{"dd/mm/yyyy", "excel_serial"},
			"granularity": "month",
		}, "45366")
		noIssue(t, iss)
		wantTime(t, v, time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC))
	})
	// The LLM writes format names of its own ("MM/YYYY", "%d/%m/%Y",
	// "excel serial"): the known formats are tried first, then every other
	// one (they never overlap), so an unknown or partial list still parses.
	t.Run("invented format names fall back to every format", func(t *testing.T) {
		cases := []struct {
			formats []any
			raw     string
			want    time.Time
		}{
			{[]any{"MM/YYYY", "MMMM YYYY", "excel_serial"}, "Maggio 2024", time.Date(2024, 5, 1, 0, 0, 0, 0, time.UTC)},
			{[]any{"MM/YYYY", "MMMM YYYY", "excel_serial"}, "04/2025", time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC)},
			{[]any{"MM/YYYY", "MMMM yyyy (it)", "excel serial"}, "45352", time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC)},
			{[]any{"%d/%m/%Y", "excel_serial"}, "14/03/1992", time.Date(1992, 3, 14, 0, 0, 0, 0, time.UTC)},
			{[]any{"dd/MM/yyyy", "excel serial"}, "10/06/2024", time.Date(2024, 6, 10, 0, 0, 0, 0, time.UTC)},
			{[]any{"excel_serial"}, "04/2025", time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC)},
		}
		for _, c := range cases {
			v, iss := parse.Run(plan.ParserDate, map[string]any{"formats": c.formats}, c.raw)
			noIssue(t, iss)
			wantTime(t, v, c.want)
		}
	})
	t.Run("unrecognized is unparseable", func(t *testing.T) {
		_, iss := parse.Run(plan.ParserDate, map[string]any{"formats": []any{"yyyy-mm-dd"}}, "gennaio")
		wantIssue(t, iss, "unparseable")
	})
}

func TestBool(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"Sì", true}, {"si", true}, {"yes", true}, {"y", true},
		{"x", true}, {"true", true}, {"1", true}, {"vero", true},
		{"no", false}, {"n", false}, {"false", false}, {"0", false}, {"falso", false},
	}
	for _, c := range cases {
		v, iss := parse.Run(plan.ParserBool, nil, c.raw)
		if iss != nil {
			t.Errorf("bool %q: unexpected issue %+v", c.raw, iss)
			continue
		}
		b, ok := v.(bool)
		if !ok {
			t.Errorf("bool %q: expected bool, got %T", c.raw, v)
			continue
		}
		if b != c.want {
			t.Errorf("bool %q = %v, want %v", c.raw, b, c.want)
		}
	}
	t.Run("empty is nil", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserBool, nil, "")
		noIssue(t, iss)
		if v != nil {
			t.Fatalf("expected nil, got %v", v)
		}
	})
	t.Run("maybe is unparseable", func(t *testing.T) {
		_, iss := parse.Run(plan.ParserBool, nil, "forse")
		wantIssue(t, iss, "unparseable")
	})
}

func TestFullName(t *testing.T) {
	t.Run("last_first with particle", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserFullName, map[string]any{"order": "last_first"}, "De Luca Mario")
		noIssue(t, iss)
		fn, ok := v.(parse.FullName)
		if !ok {
			t.Fatalf("expected parse.FullName, got %T", v)
		}
		if fn.First != "Mario" || fn.Last != "De Luca" {
			t.Fatalf("full name = %+v, want {Mario, De Luca}", fn)
		}
	})
	t.Run("first_last with particle", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserFullName, map[string]any{"order": "first_last"}, "Mario De Luca")
		noIssue(t, iss)
		fn := v.(parse.FullName)
		if fn.First != "Mario" || fn.Last != "De Luca" {
			t.Fatalf("full name = %+v, want {Mario, De Luca}", fn)
		}
	})
	t.Run("single token is ambiguous", func(t *testing.T) {
		_, iss := parse.Run(plan.ParserFullName, nil, "Mario")
		wantIssue(t, iss, "name_ambiguous")
	})
	t.Run("four units is ambiguous", func(t *testing.T) {
		_, iss := parse.Run(plan.ParserFullName, nil, "Anna Maria Di Stefano Rossi")
		wantIssue(t, iss, "name_ambiguous")
	})
	t.Run("default order is first_last", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserFullName, nil, "Anna Di Stefano")
		noIssue(t, iss)
		fn := v.(parse.FullName)
		if fn.First != "Anna" || fn.Last != "Di Stefano" {
			t.Fatalf("full name = %+v, want {Anna, Di Stefano}", fn)
		}
	})
}

func TestEmailList(t *testing.T) {
	t.Run("splits and lowercases", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserEmailList, nil, "A@x.it; b@y.com")
		noIssue(t, iss)
		emails, ok := v.([]string)
		if !ok {
			t.Fatalf("expected []string, got %T", v)
		}
		want := []string{"a@x.it", "b@y.com"}
		if len(emails) != len(want) || emails[0] != want[0] || emails[1] != want[1] {
			t.Fatalf("emails = %v, want %v", emails, want)
		}
	})
	t.Run("invalid email is unparseable", func(t *testing.T) {
		_, iss := parse.Run(plan.ParserEmailList, nil, "a@x")
		wantIssue(t, iss, "unparseable")
	})
}

func TestText(t *testing.T) {
	v, iss := parse.Run(plan.ParserText, nil, "  Anna   Maria ")
	noIssue(t, iss)
	wantString(t, v, "Anna Maria")
}

func TestInt(t *testing.T) {
	t.Run("plain integer", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserInt, nil, "42")
		noIssue(t, iss)
		wantInt(t, v, 42)
	})
	t.Run("excel float notation of an integer", func(t *testing.T) {
		v, iss := parse.Run(plan.ParserInt, nil, "42.0")
		noIssue(t, iss)
		wantInt(t, v, 42)
	})
	t.Run("fractional is unparseable", func(t *testing.T) {
		_, iss := parse.Run(plan.ParserInt, nil, "4.2")
		wantIssue(t, iss, "unparseable")
	})
}

func TestParse_EmptyRaw(t *testing.T) {
	parsers := []plan.Parser{
		plan.ParserText, plan.ParserInt, plan.ParserMoney, plan.ParserPercent,
		plan.ParserDate, plan.ParserBool, plan.ParserEmailList, plan.ParserFullName,
	}
	for _, p := range parsers {
		for _, raw := range []string{"", "   ", "\t\n"} {
			v, iss := parse.Run(p, nil, raw)
			if iss != nil {
				t.Errorf("%s %q: unexpected issue %+v", p, raw, iss)
			}
			if v != nil {
				t.Errorf("%s %q: expected nil value, got %v", p, raw, v)
			}
		}
	}
}

func TestParse_ErrorCells(t *testing.T) {
	parsers := []plan.Parser{
		plan.ParserText, plan.ParserInt, plan.ParserMoney, plan.ParserPercent,
		plan.ParserDate, plan.ParserBool, plan.ParserEmailList, plan.ParserFullName,
	}
	for _, p := range parsers {
		for _, raw := range []string{"#N/A", "#VALUE!", "#DIV/0!"} {
			_, iss := parse.Run(p, nil, raw)
			wantIssue(t, iss, "unparseable")
		}
	}
}

// The plan preview serializes parser values and issues: snake_case keys like
// every other API payload (they rendered as {"Code", "Message"} and
// {"First", "Last"}).
func TestJSONShapes(t *testing.T) {
	for _, c := range []struct {
		v    any
		want string
	}{
		{parse.Issue{Code: "unparseable", Message: "not a date"}, `{"code":"unparseable","message":"not a date"}`},
		{parse.FullName{First: "Mario", Last: "De Luca"}, `{"first_name":"Mario","last_name":"De Luca"}`},
	} {
		got, err := json.Marshal(c.v)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != c.want {
			t.Errorf("json = %s, want %s", got, c.want)
		}
	}
}
