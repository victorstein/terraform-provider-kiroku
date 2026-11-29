package provider

import (
	"bytes"
	"encoding/json"
)

// canonicalJSON re-encodes the server's JSON as jsonencode writes it: sorted keys, compact, <, > and &
// escaped. Postgres jsonb returns keys shortest first, so an imported value would otherwise diff.
// UseNumber keeps the server's number literals instead of round-tripping them through float64.
func canonicalJSON(raw json.RawMessage) (string, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return "", err
	}
	out, err := json.Marshal(value)
	return string(out), err
}
