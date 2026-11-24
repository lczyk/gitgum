package commands

import (
	"regexp"
	"slices"
	"strings"
)

// conventionalSubjectRe matches a Conventional Commits subject prefix:
//
//	type(scope)!: rest
//	type(scope)?: rest
//	type!: rest
//	type: rest
//
// Scope is permissive (anything that isn't ')'), since rendering shouldn't
// reject what git happily stored. The canonical type list mirrors the
// commit-msg hook in dotfiles.
var conventionalSubjectRe = regexp.MustCompile(
	`^(feat|fix|docs|test|refactor|chore|bench|revert|ci|perf|release)(\([^)]+\))?(!|\?)?(: )(.*)$`,
)

var conventionalFallbackRe = regexp.MustCompile(
	`^([a-z]+)(\([^)]+\))?(!|\?)?(: )(.*)$`,
)

// typeColor maps each conventional-commit type to its non-bold ANSI escape.
// The bold variant from typeBoldColor is used when the subject carries a
// `!` (intentional breakage) or `?` (unverified) suffix.
var typeColor = map[string]string{
	"feat":     ansiGreen,
	"fix":      ansiBoldRed,
	"revert":   ansiRed,
	"perf":     ansiYellow,
	"refactor": ansiMagenta,
	"bench":    ansiYellow,
	"docs":     ansiCyan,
	"test":     ansiGreen,
	"ci":       ansiCyan,
	"chore":    ansiBlue,
	"release":  ansiBoldYellow,
}

var typeBoldColor = map[string]string{
	"feat":     ansiBoldGreen,
	"fix":      ansiBoldRed,
	"revert":   ansiBoldRed,
	"perf":     ansiBoldYellow,
	"refactor": ansiBoldMagenta,
	"bench":    ansiBoldYellow,
	"docs":     ansiBoldCyan,
	"test":     ansiBoldGreen,
	"ci":       ansiBoldCyan,
	"chore":    ansiBoldBlue,
	"release":  ansiBoldYellow,
}

// colorCommitSubject colors the conventional-commit prefix of a subject
// line. Non-conventional subjects pass through unchanged. Leading whitespace
// is preserved so callers can pass a "<gap><subject>" trail directly.
//
// For `release:` commits, if the subject text after `release: ` matches one
// of the supplied tag names, that text is also rendered in bold orange.
// Pass nil tags when no tag info is available.
func colorCommitSubject(s string, tags []string) string {
	if !colorEnabled() {
		return s
	}
	lead := s[:len(s)-len(strings.TrimLeft(s, " \t"))]
	body := s[len(lead):]
	m := conventionalSubjectRe.FindStringSubmatch(body)
	unknown := false
	if m == nil {
		m = conventionalFallbackRe.FindStringSubmatch(body)
		if m == nil {
			return s
		}
		unknown = true
	}
	typ, scope, suffix, sep, rest := m[1], m[2], m[3], m[4], m[5]

	var col string
	if unknown {
		col = ansiBrightMagenta
		if suffix == "!" || suffix == "?" {
			col = ansiBoldBrightMagenta
		}
	} else {
		col = typeColor[typ]
		if suffix == "!" || suffix == "?" {
			col = typeBoldColor[typ]
		}
	}

	var b strings.Builder
	b.WriteString(lead)
	b.WriteString(col + typ + ansiReset)
	if scope != "" {
		// parens in the type colour, inner text dim (matches the
		// `gg tree --follow` timer styling).
		inner := scope[1 : len(scope)-1]
		b.WriteString(col + "(" + ansiReset)
		b.WriteString(ansiDim + ansiItalic + inner + ansiReset)
		b.WriteString(col + ")" + ansiReset)
	}
	switch suffix {
	case "!":
		b.WriteString(ansiBoldRed + "!" + ansiReset)
	case "?":
		b.WriteString(ansiBoldYellow + "?" + ansiReset)
	}
	b.WriteString(col + sep + ansiReset)
	if typ == "release" && matchesAnyTag(rest, tags) {
		b.WriteString(ansiBoldYellow + rest + ansiReset)
	} else {
		b.WriteString(rest)
	}
	return b.String()
}

// matchesAnyTag reports whether rest (trimmed) equals any of the supplied
// tag names. Used to highlight `release:` subjects whose text matches one
// of the tags decorating the same commit.
func matchesAnyTag(rest string, tags []string) bool {
	r := strings.TrimSpace(rest)
	if r == "" {
		return false
	}
	return slices.Contains(tags, r)
}
