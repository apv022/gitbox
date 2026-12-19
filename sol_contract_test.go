package main

import (
	"encoding/json"
	"testing"
)

func TestSignedHostContract(t *testing.T) {
	var m struct {
		ID, UI, Exec, Version string
		Paired                bool `json:"paired_ui"`
		Updates               struct{ Method, Format, Publisher string }
	}
	if err := json.Unmarshal(manifest, &m); err != nil {
		t.Fatal(err)
	}
	if m.ID != "git" || m.UI != "/" || !m.Paired || m.Exec != "ritbox" || m.Updates.Method != "sol-channel" || m.Updates.Format != "sol-app" || m.Updates.Publisher != "install" {
		t.Fatal("invalid signed bundle contract")
	}
}
