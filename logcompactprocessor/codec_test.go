// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package logcompactprocessor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// decodeBody is the reference decoder a backend implements: it restores any
// body written by the processor. lookup maps a template ID to its canonical
// template as shipped in dictionary records.
func decodeBody(body string, lookup func(id string) (string, bool)) (string, string) {
	switch {
	case strings.HasPrefix(body, markerEscaped):
		return body[len(markerEscaped):], "escaped"
	case strings.HasPrefix(body, markerEncoded):
		id, ok := encodedID(body)
		if !ok {
			return body, "invalid"
		}
		canonical, ok := lookup(id)
		if !ok {
			return body, "missing_template"
		}
		out, ok := decodeEvent(body, canonical)
		if !ok {
			return body, "invalid"
		}
		return out, "decoded"
	default:
		return body, "not_encoded"
	}
}

func TestBase62(t *testing.T) {
	assert.Equal(t, "0", base62(0))
	assert.Equal(t, "z", base62(61))
	assert.Equal(t, "10", base62(62))
	assert.Equal(t, "LygHa16AHYF", base62(^uint64(0)))
}

func TestTemplateIDIsStable(t *testing.T) {
	// Same canonical template, same ID, on every collector.
	c := canonicalTemplate([]string{"user ", " logged in from ", ""})
	assert.Equal(t, templateID(c), templateID(c))
	assert.NotEqual(t, templateID(c), templateID(canonicalTemplate([]string{"user  ", " logged in from ", ""})))
}

func TestEscapeRoundTrip(t *testing.T) {
	for _, s := range []string{"", "a|b", `a\b`, "a\nb\r\n", `\|\n|\\`, "|", `\`} {
		var b strings.Builder
		escapeTo(&b, s)
		out, ok := splitUnescape(b.String())
		require.True(t, ok)
		require.Equal(t, []string{s}, out, "input %q", s)
	}
	_, ok := splitUnescape(`bad\x`)
	assert.False(t, ok)
	_, ok = splitUnescape(`trailing\`)
	assert.False(t, ok)
}

func TestSplitToken(t *testing.T) {
	assert.Equal(t, []piece{{isVar: true}}, splitToken("<*>"))
	assert.Equal(t, []piece{{lit: "ip="}, {isVar: true}, {lit: ","}}, splitToken("ip=<ip>,"))
	assert.Equal(t, []piece{{lit: "a<b c>"}}, splitToken("a<b c>"))
	assert.Equal(t, []piece{{lit: "<>"}}, splitToken("<>"))
	assert.Equal(t, []piece{{lit: "x<"}}, splitToken("x<"))
}

// roundTrip aligns, encodes and decodes body against tmpl.
func roundTrip(t *testing.T, body, tmpl string) (enc string, values []string) {
	t.Helper()
	segs, vals, ok := align(body, tmpl)
	require.True(t, ok, "align %q / %q", body, tmpl)
	canonical := canonicalTemplate(segs)
	enc = encodeEvent(templateID(canonical), vals)
	dec, ok := decodeEvent(enc, canonical)
	require.True(t, ok)
	require.Equal(t, body, dec)
	require.Equal(t, body, reconstruct(segs, vals))
	return enc, vals
}

func TestAlignCases(t *testing.T) {
	tests := []struct {
		name, body, tmpl string
		values           []string
	}{
		{"simple", "user alice logged in from 10.0.0.1", "user <*> logged in from <*>", []string{"alice", "10.0.0.1"}},
		{"multiple spaces", "user  alice   logged in", "user  <*>   logged in", []string{"alice"}},
		{"multiple spaces wildcarded empties", "a  b", "a <*> b", []string{""}},
		{"tabs inside tokens", "k=v\tx=1 done", "<*> done", []string{"k=v\tx=1"}},
		{"leading and trailing whitespace", " \t user bob \n", "user <*>", []string{"bob"}},
		{"pipe", "op a|b ok", "op <*> ok", []string{"a|b"}},
		{"backslash", `path C:\tmp\x ok`, "path <*> ok", []string{`C:\tmp\x`}},
		{"multiline value", "line1 a\nb end", "line1 <*> end", []string{"a\nb"}},
		{"pipe in literal", "a|b <*> c", "a|b <*> c", []string{"<*>"}},
		{"mask token", "from ip=10.0.0.1, ok", "from ip=<ip>, ok", []string{"10.0.0.1"}},
		{"two masks in token", "a1b2c", "a<x>b<y>c", []string{"1", "2"}},
		{"utf8", "utilisateur élodie connecté 😀", "utilisateur <*> connecté <*>", []string{"élodie", "😀"}},
		{"marker prefix", "@lc1|abc value 7", "@lc1|abc value <*>", []string{"7"}},
		{"no variables", "service started", "service started", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, vals := roundTrip(t, tt.body, tt.tmpl)
			assert.Equal(t, tt.values, vals)
		})
	}
}

func TestAlignRejects(t *testing.T) {
	tests := []struct{ name, body, tmpl string }{
		{"empty body", "", "<*>"},
		{"whitespace body", " \t\n", "<*>"},
		{"empty template", "abc", ""},
		{"token count", "a b c", "a <*>"},
		{"literal differs", "user alice logged out", "user <*> logged in"},
		{"extra delimiters", "a,b,c", "a b c"},
		{"adjacent variables", "ab", "<*><*>"},
		{"prefix literal differs", "ip:1", "ip=<ip>"},
		{"suffix literal differs", "1;", "<x>,"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, ok := align(tt.body, tt.tmpl)
			assert.False(t, ok)
		})
	}
}

func TestDecodeRejectsMalformed(t *testing.T) {
	c := canonicalTemplate([]string{"a ", ""})
	_, ok := decodeEvent("@lc1|X|1|2", c) // too many values
	assert.False(t, ok)
	_, ok = decodeEvent("@lc1|X", c) // too few values
	assert.False(t, ok)
	_, ok = decodeEvent("@lc1|X|bad\\q", c)
	assert.False(t, ok)
	_, ok = decodeEvent("nope", c)
	assert.False(t, ok)
	_, ok = encodedID("@lc1|")
	assert.False(t, ok)
}

// vector is a shared test case for every decoder implementation.
type vector struct {
	Name       string `json:"name"`
	Body       string `json:"body"`
	Template   string `json:"template"`
	ID         string `json:"id"`
	Dictionary string `json:"dictionary"`
	Encoded    string `json:"encoded"`
}

// TestVectors checks the shared vectors in testdata/vectors.json. Set
// UPDATE_VECTORS=1 to regenerate them.
func TestVectors(t *testing.T) {
	cases := []struct{ name, body, tmpl string }{
		{"simple", "user alice logged in from 10.0.0.1", "user <*> logged in from <*>"},
		{"spaces_tabs", "  GET\t/index  took <*> 12 ms ", "GET\t/index  took <*> <*> ms"},
		{"escapes", "path C:\\a|b\nnext\r end", "path <*> end"},
		{"marker_like", "@lc1|zz says @lc1d|y", "@lc1|zz says <*>"},
		{"utf8", "connexion refusée pour 😀 depuis 10.1.1.1", "connexion refusée pour <*> depuis <*>"},
	}
	var got []vector
	for _, c := range cases {
		segs, vals, ok := align(c.body, c.tmpl)
		require.True(t, ok, c.name)
		canonical := canonicalTemplate(segs)
		id := templateID(canonical)
		got = append(got, vector{
			Name: c.name, Body: c.body, Template: canonical, ID: id,
			Dictionary: dictionaryBody(id, canonical), Encoded: encodeEvent(id, vals),
		})
	}
	path := filepath.Join("testdata", "vectors.json")
	if os.Getenv("UPDATE_VECTORS") == "1" {
		b, err := json.MarshalIndent(got, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, append(b, '\n'), 0o600))
	}
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	var want []vector
	require.NoError(t, json.Unmarshal(b, &want))
	require.Equal(t, want, got)
	for _, v := range want {
		out, status := decodeBody(v.Encoded, func(id string) (string, bool) { return v.Template, id == v.ID })
		assert.Equal(t, "decoded", status)
		assert.Equal(t, v.Body, out)
	}
}
