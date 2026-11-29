package provider

import "testing"

func TestCanonicalJSON(t *testing.T) {
	for raw, want := range map[string]string{
		`{"scrub":true,"budgets":{"dayBytes":1000}}`: `{"budgets":{"dayBytes":1000},"scrub":true}`,
		`{"b": [1, 2.5], "a": "<&>"}`:                `{"a":"\u003c\u0026\u003e","b":[1,2.5]}`,
	} {
		if got, err := canonicalJSON([]byte(raw)); err != nil || got != want {
			t.Errorf("canonicalJSON(%s) = %s, %v; want %s", raw, got, err, want)
		}
	}
}
