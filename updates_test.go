package main

import (
	"encoding/json"
	"github.com/apv022/sol/sdk/go/sol"
	"net/http/httptest"
	"strings"
	"testing"
)

// The daemon owns trust and binding. A local build declares the SDK
// format but cannot name itself an authorized publisher.
func TestUpdateContract(t *testing.T) {
	m, err := sol.ParseManifest(manifest)
	if err != nil || m.ID != appID || appID != "git" || m.Version == "" || m.Exec != "ritbox" {
		t.Fatal("invalid install identity", err)
	}
	var src struct {
		Updates map[string]string
		Paired  bool `json:"paired_ui"`
	}
	if json.Unmarshal(manifest, &src) != nil || !src.Paired || len(src.Updates) != 3 || src.Updates["method"] != "sol-channel" || src.Updates["publisher"] != "install" || src.Updates["format"] != "sol-app" {
		t.Fatal("unexpected update declaration")
	}
	s := newSite(t, nil)
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/-/admin", nil)
	req.Header.Set("Sol-Self", "1")
	s.f.solHandler().ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), m.ID+" · "+m.Version) {
		t.Fatal("missing owner version", w.Code)
	}
}
