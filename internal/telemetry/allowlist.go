package telemetry

import (
	"log/slog"
	"regexp"
	"strings"

	"github.com/posthog/posthog-go/v2"
)

// AllowedProps is the set of product event properties that may leave the
// process. Everything else (row data, names, amounts, ...) is dropped by
// BeforeSend. Only the explicit "$" keys in allowedDollar (and the prefixes in
// allowedDollarPrefixes) pass through as well.
//
// These are read-only membership sets, populated at init and never mutated:
// a map is the idiomatic O(1) membership test and concurrent readers are safe.
var AllowedProps = map[string]struct{}{
	"import_job_id": {}, "file_size": {}, "file_ext": {}, "sheet_count": {},
	"rows": {}, "columns_kept": {}, "columns_pruned": {}, "plan_source": {},
	"columns_changed": {}, "links": {}, "creates": {}, "merges": {},
	"changed_preselections": {}, "take_file": {}, "keep_db": {}, "records": {},
	"batches": {}, "stale": {}, "duration_ms": {}, "variant": {},
	"job_kind": {}, "attempt": {},
	// pipeline funnels and job-report counters
	"stage": {}, "sheets": {}, "duplicate_of": {}, "committed": {}, "dropped": {},
	// the diff result counters (import_diffed) and its scope
	"within_file": {}, "db_vs_file": {}, "blocked": {}, "scope": {}, "stale_matches": {},
	// LLM call metadata that is not content.
	"retries": {}, "schema_valid": {},
	// default event properties
	"service": {}, "version": {}, "env": {},
}

// allowedDollar lists the "$" keys that may be sent. $set, $set_once, $unset,
// $groups and $group_set are deliberately absent: they can carry person data.
// $ai_input/$ai_output are handled separately (only on $ai_generation).
// Besides the keys required by the brief, the SDK itself adds the system
// context keys ($os, $os_distro, $os_version, $go_version, $host, $timezone,
// $raw_user_agent) and request-context $response_status_code.
var allowedDollar = map[string]struct{}{
	"$session_id": {}, "$current_url": {}, "$request_method": {}, "$request_path": {},
	"$user_agent": {}, "$raw_user_agent": {}, "$ip": {}, "$geoip_disable": {},
	"$is_server": {}, "$process_person_profile": {}, "$lib": {}, "$lib_version": {},
	"$exception_list": {}, "$exception_fingerprint": {}, "$exception_level": {},
	"$exception_source": {}, "$debug_images": {}, "$active_feature_flags": {},
	"$response_status_code": {}, "$os": {}, "$os_distro": {}, "$os_version": {},
	"$go_version": {}, "$host": {}, "$timezone": {},
}

var allowedDollarPrefixes = []string{"$feature/"}

const aiGenerationEvent = "$ai_generation"

func allowed(key, event string) bool {
	if !strings.HasPrefix(key, "$") {
		_, ok := AllowedProps[key]
		return ok
	}
	if key == "$ai_input" || key == "$ai_output" {
		return event == aiGenerationEvent
	}
	if strings.HasPrefix(key, "$ai_") {
		return true
	}
	if _, ok := allowedDollar[key]; ok {
		return true
	}
	for _, p := range allowedDollarPrefixes {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

func filterProps(p posthog.Properties, event string) posthog.Properties {
	if p == nil {
		return nil
	}
	out := make(posthog.Properties, len(p))
	for k, v := range p {
		if allowed(k, event) {
			out[k] = v
		} else if !strings.HasPrefix(k, "$") {
			// Debug only: dropping a key is normal (the allow-list is a safety
			// net), but it should be visible when someone hunts for a property.
			slog.Debug("telemetry: property dropped by allow-list", "key", k)
		}
	}
	return out
}

const maxExceptionText = 300

var (
	reQuoted = regexp.MustCompile("\"[^\"]*\"|'[^']*'|`[^`]*`")
	reDigits = regexp.MustCompile(`\d{3,}`)
	reEmail  = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
)

// scrub removes likely row data from free text: emails, quoted substrings and
// long digit runs; then truncates.
func scrub(s string) string {
	s = reEmail.ReplaceAllString(s, "<email>")
	s = reQuoted.ReplaceAllString(s, `"…"`)
	s = reDigits.ReplaceAllString(s, "#")
	if r := []rune(s); len(r) > maxExceptionText {
		s = string(r[:maxExceptionText])
	}
	return s
}

// beforeSend strips every non-allow-listed property from outgoing events and
// scrubs exception text. Message types other than Capture and Exception
// (Identify, Alias, GroupIdentify, ...) are dropped.
func beforeSend(msg posthog.Message) posthog.Message {
	switch m := msg.(type) {
	case posthog.Capture:
		m.Properties = filterProps(m.Properties, m.Event)
		m.Groups = nil
		return m
	case posthog.Exception:
		m.Properties = filterProps(m.Properties, "$exception")
		items := make([]posthog.ExceptionItem, len(m.ExceptionList))
		for i, it := range m.ExceptionList {
			it.Type = scrub(it.Type)
			it.Value = scrub(it.Value)
			items[i] = it
		}
		m.ExceptionList = items
		return m
	default:
		return nil
	}
}
