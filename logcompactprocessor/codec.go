// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package logcompactprocessor // import "github.com/zmour/otel-logcompact-processor/logcompactprocessor"

import (
	"strings"
	"unicode"

	"github.com/zeebo/xxh3"
)

const (
	// markerFamily prefixes every body this processor writes. A raw body that
	// starts with it is escaped so it can never be mistaken for an encoded one.
	markerFamily = "@lc"
	// markerEncoded starts an encoded event body: "@lc1|<id>|<v1>|...|<vN>".
	markerEncoded = "@lc1|"
	// markerDictionary starts a dictionary body: "@lc1d|<id>|<s0>|...|<sN>".
	markerDictionary = "@lc1d|"
	// markerEscaped starts a raw body that itself began with markerFamily.
	markerEscaped = "@lc1!"
)

const base62Alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// base62 renders v with the alphabet 0-9A-Za-z, most significant digit first.
func base62(v uint64) string {
	if v == 0 {
		return "0"
	}
	var buf [11]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = base62Alphabet[v%62]
		v /= 62
	}
	return string(buf[i:])
}

// templateID returns the stable ID of a canonical template.
func templateID(canonical string) string {
	return base62(xxh3.HashString(canonical))
}

// escapeTo appends s to b with '\', '|', LF and CR escaped.
func escapeTo(b *strings.Builder, s string) {
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\\':
			b.WriteString(`\\`)
		case '|':
			b.WriteString(`\|`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		default:
			b.WriteByte(c)
		}
	}
}

// splitUnescape splits s on unescaped '|' and unescapes every field. It
// returns false when s holds an unknown or truncated escape sequence.
func splitUnescape(s string) ([]string, bool) {
	fields := make([]string, 0, 8)
	var cur strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '|':
			fields = append(fields, cur.String())
			cur.Reset()
		case '\\':
			if i+1 >= len(s) {
				return nil, false
			}
			i++
			switch s[i] {
			case '\\':
				cur.WriteByte('\\')
			case '|':
				cur.WriteByte('|')
			case 'n':
				cur.WriteByte('\n')
			case 'r':
				cur.WriteByte('\r')
			default:
				return nil, false
			}
		default:
			cur.WriteByte(c)
		}
	}
	return append(fields, cur.String()), true
}

// canonicalTemplate serialises literal segments into the exact template that
// is hashed and shipped in dictionary records.
func canonicalTemplate(segments []string) string {
	var b strings.Builder
	for i, s := range segments {
		if i > 0 {
			b.WriteByte('|')
		}
		escapeTo(&b, s)
	}
	return b.String()
}

// encodeEvent builds an encoded event body.
func encodeEvent(id string, values []string) string {
	var b strings.Builder
	b.WriteString(markerEncoded)
	b.WriteString(id)
	for _, v := range values {
		b.WriteByte('|')
		escapeTo(&b, v)
	}
	return b.String()
}

// dictionaryBody builds the body of a dictionary record.
func dictionaryBody(id, canonical string) string {
	return markerDictionary + id + "|" + canonical
}

// decodeEvent restores the original body of an encoded event given the
// canonical template of its ID. ok is false if the body is malformed or does
// not fit the template.
func decodeEvent(encoded, canonical string) (string, bool) {
	if !strings.HasPrefix(encoded, markerEncoded) {
		return "", false
	}
	fields, ok := splitUnescape(encoded[len(markerEncoded):])
	if !ok || len(fields) == 0 {
		return "", false
	}
	segments, ok := splitUnescape(canonical)
	if !ok || len(segments) != len(fields) {
		return "", false
	}
	values := fields[1:]
	var b strings.Builder
	for i, s := range segments {
		b.WriteString(s)
		if i < len(values) {
			b.WriteString(values[i])
		}
	}
	return b.String(), true
}

// encodedID returns the template ID of an encoded event body.
func encodedID(encoded string) (string, bool) {
	if !strings.HasPrefix(encoded, markerEncoded) {
		return "", false
	}
	rest := encoded[len(markerEncoded):]
	if i := strings.IndexByte(rest, '|'); i >= 0 {
		rest = rest[:i]
	}
	return rest, rest != ""
}

// piece is one part of a template token: a literal or a variable.
type piece struct {
	lit   string
	isVar bool
}

// isVariableName reports whether s (without the angle brackets) names a Drain
// wildcard "*" or a masking-rule token such as "ip".
func isVariableName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r == '<' || r == '>' || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

// splitToken splits a template token into literal and variable pieces.
func splitToken(tok string) []piece {
	var out []piece
	start := 0
	for i := 0; i < len(tok); i++ {
		if tok[i] != '<' {
			continue
		}
		j := strings.IndexByte(tok[i+1:], '>')
		if j < 0 {
			break
		}
		if !isVariableName(tok[i+1 : i+1+j]) {
			continue
		}
		if i > start {
			out = append(out, piece{lit: tok[start:i]})
		}
		out = append(out, piece{isVar: true})
		i += j + 1
		start = i + 1
	}
	if start < len(tok) {
		out = append(out, piece{lit: tok[start:]})
	}
	return out
}

// matchToken aligns one body token with one template token and returns the
// values of the token's variables.
func matchToken(tmplTok, bodyTok string) ([]string, bool) {
	pieces := splitToken(tmplTok)
	hasVar := false
	for i, p := range pieces {
		if p.isVar {
			hasVar = true
			if i > 0 && pieces[i-1].isVar {
				return nil, false // adjacent variables are ambiguous
			}
		}
	}
	if !hasVar {
		return nil, tmplTok == bodyTok
	}
	var values []string
	pos := 0
	for i, p := range pieces {
		if !p.isVar {
			if i == 0 {
				if !strings.HasPrefix(bodyTok, p.lit) {
					return nil, false
				}
				pos = len(p.lit)
			}
			continue
		}
		// p is a variable: it ends where the next literal starts.
		if i+1 >= len(pieces) {
			values = append(values, bodyTok[pos:])
			pos = len(bodyTok)
			break
		}
		next := pieces[i+1].lit
		var end int
		if i+2 >= len(pieces) {
			if !strings.HasSuffix(bodyTok[pos:], next) {
				return nil, false
			}
			end = len(bodyTok) - len(next)
		} else {
			k := strings.Index(bodyTok[pos:], next)
			if k < 0 {
				return nil, false
			}
			end = pos + k
		}
		values = append(values, bodyTok[pos:end])
		pos = end + len(next)
	}
	return values, pos == len(bodyTok)
}

// align splits body into the literal segments of its exact template and the
// variable values, following the token layout of the Drain template tmpl.
// Segments and values interleave: s0 v1 s1 ... vN sN.
func align(body, tmpl string) (segments, values []string, ok bool) {
	core := strings.TrimLeftFunc(body, unicode.IsSpace)
	prefix := body[:len(body)-len(core)]
	core = strings.TrimRightFunc(core, unicode.IsSpace)
	suffix := body[len(prefix)+len(core):]
	if core == "" || tmpl == "" {
		return nil, nil, false
	}
	bodyToks := strings.Split(core, " ")
	tmplToks := strings.Split(tmpl, " ")
	if len(bodyToks) != len(tmplToks) {
		return nil, nil, false
	}
	var cur strings.Builder
	cur.WriteString(prefix)
	for i, bt := range bodyToks {
		if i > 0 {
			cur.WriteByte(' ')
		}
		tt := tmplToks[i]
		vals, ok := matchToken(tt, bt)
		if !ok {
			return nil, nil, false
		}
		if len(vals) == 0 {
			cur.WriteString(bt)
			continue
		}
		lits := tokenLiterals(tt)
		for j, v := range vals {
			cur.WriteString(lits[j])
			segments = append(segments, cur.String())
			cur.Reset()
			values = append(values, v)
		}
		cur.WriteString(lits[len(vals)])
	}
	cur.WriteString(suffix)
	segments = append(segments, cur.String())
	return segments, values, true
}

// tokenLiterals returns the literal text around the variables of a template
// token: one more entry than there are variables. Since matchToken verified
// the body token against these literals, they equal the body bytes.
func tokenLiterals(tmplTok string) []string {
	lits := []string{""}
	for _, p := range splitToken(tmplTok) {
		if p.isVar {
			lits = append(lits, "")
			continue
		}
		lits[len(lits)-1] += p.lit
	}
	return lits
}

// reconstruct interleaves segments and values.
func reconstruct(segments, values []string) string {
	var b strings.Builder
	for i, s := range segments {
		b.WriteString(s)
		if i < len(values) {
			b.WriteString(values[i])
		}
	}
	return b.String()
}
