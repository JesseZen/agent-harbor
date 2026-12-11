package main

import (
	"encoding/json"
	"os"
	"testing"
)

func TestP3PrivateConfigDoesNotFingerprintImage(t *testing.T) {
	dir, e := os.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer dir.Close()
	cfg := func(hooks bool, mcp bool) func(string, any, any) error {
		return func(method string, _ any, out any) error {
			if method == "configRequirements/read" {
				*out.(*json.RawMessage) = json.RawMessage(`{"requirements":null}`)
				return nil
			}
			features, _ := json.Marshal(map[string]bool{"hooks": hooks})
			c := map[string]json.RawMessage{"features": features}
			if mcp {
				c["mcp_servers"] = json.RawMessage(`{"example":{}}`)
			}
			*out.(*codexConfigRead) = codexConfigRead{Config: c}
			return nil
		}
	}
	for _, tc := range []struct{ hooks, mcp bool }{{true, false}, {false, true}} {
		cfgID, id, e := inspectPoolAdmission(cfg(tc.hooks, tc.mcp), dir.Name(), dir)
		if e != nil || cfgID == "" || id != "" {
			t.Fatalf("private config demanded a binary digest: %v", e)
		}
	}
	if _, _, e := inspectPoolAdmission(cfg(false, false), dir.Name(), dir); e == nil {
		t.Fatal("eligible config bypassed executable fingerprint")
	}
}
