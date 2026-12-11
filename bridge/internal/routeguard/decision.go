package routeguard

// A protocol-neutral decision at the protected egress boundary. Callers own
// how they authenticate a native peer, observe a primary conversation and
// publish a committed route. No body field can change this authority.
import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

const MaxBody = 32 << 20

var ErrUnqualified = errors.New("unqualified live route or request envelope")

type Selection struct {
	Window     string
	Run        string
	Native     string // empty only when the verified caller does not yet require a mounted native identity
	Generation uint64
	Route      string
	Binding    string
}

type Grant struct {
	Route   string
	Receipt string
}

func ValidReceipt(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// Authorize requires independently obtained current evidence to match the
// frozen window/run/native/epoch/selector snapshot and the reviewed destination.
// operationReceipt is from the trusted catalogue, never the native request.
func Authorize(frozen, current Selection, operationReceipt string) (Grant, error) {
	if frozen != current || frozen.Window == "" || frozen.Run == "" || frozen.Route == "" || !ValidReceipt(frozen.Binding) || !ValidReceipt(operationReceipt) {
		return Grant{}, ErrUnqualified
	}
	return Grant{Route: frozen.Route, Receipt: operationReceipt}, nil
}

type skipJSON struct{}

func (*skipJSON) UnmarshalJSON([]byte) error { return nil }

// PinModel preserves all other byte ranges. No last-key-wins fields,
// confusable selectors, alternate routing instructions or trailing data.
func PinModel(body []byte, reviewed string, additionalForbidden ...string) ([]byte, string, error) {
	if !utf8.Valid(body) || len(body) > MaxBody || reviewed == "" || len(reviewed) > 256 || !utf8.ValidString(reviewed) {
		return nil, "", ErrUnqualified
	}
	d := json.NewDecoder(bytes.NewReader(body))
	t, e := d.Token()
	if e != nil || t != json.Delim('{') {
		return nil, "", ErrUnqualified
	}
	start, end := -1, -1
	var hint string
	seen := map[string]bool{}
	for d.More() {
		k, e := d.Token()
		key, ok := k.(string)
		if e != nil || !ok || len(key) > 128 || len(seen) >= 256 || seen[key] || (strings.EqualFold(key, "model") && key != "model") {
			return nil, "", ErrUnqualified
		}
		seen[key] = true
		switch strings.ToLower(key) {
		case "provider", "provider_options", "routing", "fallback", "fallbacks", "models", "base_url", "api_base", "api_key":
			return nil, "", ErrUnqualified
		}
		for _, forbidden := range additionalForbidden {
			if strings.EqualFold(key, forbidden) {
				return nil, "", ErrUnqualified
			}
		}
		if key != "model" {
			if d.Decode(&skipJSON{}) != nil {
				return nil, "", ErrUnqualified
			}
			continue
		}
		var raw json.RawMessage
		if d.Decode(&raw) != nil || json.Unmarshal(raw, &hint) != nil || hint == "" || len(hint) > 256 {
			return nil, "", ErrUnqualified
		}
		end = int(d.InputOffset())
		start = end - len(raw)
	}
	t, e = d.Token()
	if e != nil || t != json.Delim('}') || start < 0 {
		return nil, "", ErrUnqualified
	}
	if _, e = d.Token(); e != io.EOF {
		return nil, "", ErrUnqualified
	}
	if hint == reviewed {
		return body, hint, nil
	}
	q, _ := json.Marshal(reviewed)
	out := make([]byte, 0, len(body)-(end-start)+len(q))
	out = append(out, body[:start]...)
	out = append(out, q...)
	out = append(out, body[end:]...)
	return out, hint, nil
}
