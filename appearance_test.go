package main

import (
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestAppearanceContrast(t *testing.T) {
	ratio := func(a, b string) float64 {
		lum := func(v string) float64 {
			b, err := hex.DecodeString(v[1:])
			if err != nil {
				t.Fatal(err)
			}
			return luminance(b) + .05
		}
		x, y := lum(a), lum(b)
		return max(x, y) / min(x, y)
	}
	for _, light := range []bool{true, false} {
		check := func(a appearance) {
			t.Helper()
			c := a.colors(light)
			fill := "#242424"
			if light {
				fill = "#f0f0ee"
			}
			for _, bg := range []string{fill, c.Soft, c.On} {
				if r := ratio(c.Accent, bg); r < 4.5 {
					t.Fatalf("%s accent %s on %s contrast %.3f", a.key(), c.Accent, bg, r)
				}
			}
		}
		for _, p := range accentPresets {
			check(appearance{"system", p.Name})
		}
		for r := 0; r < 256; r += 17 {
			for g := 0; g < 256; g += 17 {
				for b := 0; b < 256; b += 17 {
					check(appearance{"system", fmt.Sprintf("#%02x%02x%02x", r, g, b)})
				}
			}
		}
	}
}

func TestAppearanceBrowser(t *testing.T) {
	s := newSite(t, nil)
	b := s.browser()
	page := "/-/appearance"
	css := page + ".css"
	_, base := b.get(css)
	if !strings.Contains(base, "prefers-color-scheme:light") || !strings.Contains(base, "--accent:#eeeeeb") {
		t.Fatal("expected neutral system default")
	}
	form := url.Values{"mode": {"dark"}, "accent": {"custom"}, "custom": {"#ffaa00"}, "op": {"preview"}}
	if code, _, body := b.post(page, page, form); code != 200 || !strings.Contains(body, "preview=dark.%23ffaa00") {
		t.Fatalf("preview missing (%d): %s", code, body)
	}
	if _, body := b.get(css); body != base {
		t.Fatal("preview changed saved CSS")
	}
	form.Set("op", "save")
	if code, redirect, _ := b.post(page, page, form); code != 303 || redirect != page {
		t.Fatal("save failed")
	}
	_, saved := b.get(css)
	if !strings.Contains(saved, "--accent:#ffaa00") || strings.Contains(saved, "color-scheme:light") {
		t.Fatal("missing saved accent or incorrect theme")
	}
	if _, body := s.browser().get(css); body != base {
		t.Fatal("appearance leaked to another browser")
	}
	for _, invalid := range []string{"forest", "#bad", "123456", "#ffffff;url()", "#gggggg", "</style>"} {
		form.Set("custom", invalid)
		if code, _, _ := b.post(page, page, form); code != 400 {
			t.Fatalf("accepted malformed color %q", invalid)
		}
	}
	if _, body := b.get(css + "?preview=light.bad%7D"); body != saved {
		t.Fatal("invalid preview changed saved output")
	}
	if code, _, _ := b.post(page, page, url.Values{"op": {"reset"}}); code != 303 {
		t.Fatal("reset failed")
	}
	if _, body := b.get(css); body != base {
		t.Fatal("reset failed to restore system default")
	}
}

func TestAppearanceSolPersistence(t *testing.T) {
	f := testForge(t)
	request := func(device, agent, path string, form url.Values) *httptest.ResponseRecorder {
		method := "GET"
		if form != nil {
			method = "POST"
		}
		r := httptest.NewRequest(method, "/-/appearance"+path, strings.NewReader(form.Encode()))
		r.Header.Set("Sol-Self", "1")
		r.Header.Set("Sol-Device", device)
		r.Header.Set("Sol-Agent", agent)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		f.solWeb(w, r)
		return w
	}
	page := request("phone", "", "", nil)
	csrf := csrfField.FindStringSubmatch(page.Body.String())[1]
	form := url.Values{"mode": {"light"}, "accent": {"forest"}, "op": {"save"}, "csrf": {csrf}}
	if request("tablet", "", "", form).Code != http.StatusForbidden || request("phone", "bot", "", form).Code != http.StatusForbidden {
		t.Fatal("another device or agent changed the setting")
	}
	if w := request("phone", "", "", form); w.Code != 303 || w.Header().Get("Set-Cookie") != "" {
		t.Fatal("unexpected Sol save response")
	}
	var err error
	f, err = openForge(f.root)
	if err != nil {
		t.Fatal(err)
	}
	for _, device := range []string{"phone", "tablet"} {
		w := request(device, "", ".css", nil)
		if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || strings.Contains(w.Body.String(), "--accent:#2e6b2f") != (device == "phone") {
			t.Fatalf("preference not private to phone: %s", device)
		}
	}
}
