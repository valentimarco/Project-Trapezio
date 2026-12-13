package parse

import (
	"strings"
)

// surnameParticles stick to the token that follows them, so "De Luca" counts
// as one name unit. Matched case-insensitively.
var surnameParticles = map[string]bool{
	"de": true, "di": true, "da": true, "del": true, "della": true,
	"dei": true, "lo": true, "la": true, "dal": true,
	"van": true, "von": true, "mc": true,
}

// fullName splits a person's name into first and last name. Particles attach
// to the surname. A name of 1 unit or more than 3 units after attaching
// particles is name_ambiguous; with 3 units the surname is the last one
// (first_last) or the first one (last_first).
func fullName(opts map[string]any, raw string) (Value, *Issue) {
	order := "first_last"
	if o, ok := optString(opts, "order"); ok && o != "" {
		order = o
	}

	tokens := strings.Fields(text(raw))
	units := make([]string, 0, len(tokens))
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if surnameParticles[strings.ToLower(tok)] && i+1 < len(tokens) {
			units = append(units, tok+" "+tokens[i+1])
			i++
			continue
		}
		units = append(units, tok)
	}

	switch len(units) {
	case 2:
		if order == "last_first" {
			return FullName{First: units[1], Last: units[0]}, nil
		}
		return FullName{First: units[0], Last: units[1]}, nil
	case 3:
		if order == "last_first" {
			return FullName{First: units[2], Last: units[0] + " " + units[1]}, nil
		}
		return FullName{First: units[0] + " " + units[1], Last: units[2]}, nil
	default:
		return nil, &Issue{Code: IssueNameAmbiguous, Message: "cannot split name: " + raw}
	}
}
