package main

import (
	"encoding/hex"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Preferences are untrusted, including the saved browser cookie. The only
// variable CSS comes from known tokens or re-encoded RGB bytes.
type appearance struct{ Mode, Accent string }

func (a appearance) key() string { return a.Mode + "." + a.Accent }

func (a appearance) Custom() string {
	if strings.HasPrefix(a.Accent, "#") {
		return a.Accent
	}
	return "#906235"
}

var defaultAppearance = appearance{"system", "neutral"}

// Accent / on-accent / soft roles from the UI kit.
type accentRoles struct{ Accent, On, Soft string }

var accentPresets = []struct {
	Label, Name string
	Light, Dark accentRoles
}{
	{"Neutral", "neutral", accentRoles{"#272725", "#ffffff", "#e9e9e6"}, accentRoles{"#eeeeeb", "#151514", "#30302f"}},
	{"Forest", "forest", accentRoles{"#2e6b2f", "#ffffff", "#e4f2e3"}, accentRoles{"#94d98f", "#0d2a0e", "#1f3820"}},
	{"Teal", "teal", accentRoles{"#0b6670", "#ffffff", "#def2f3"}, accentRoles{"#6fd3dc", "#062226", "#163639"}},
	{"Plum", "plum", accentRoles{"#7a3a8c", "#ffffff", "#f4e8f7"}, accentRoles{"#e0a9ee", "#2a0f33", "#3a2442"}},
	{"Rust", "rust", accentRoles{"#a2401a", "#ffffff", "#fbe9e1"}, accentRoles{"#ffab88", "#341306", "#42261c"}},
}

func parseAppearance(key string) (appearance, bool) {
	mode, accent, ok := strings.Cut(key, ".")
	if !ok || (mode != "system" && mode != "light" && mode != "dark") {
		return defaultAppearance, false
	}
	for _, preset := range accentPresets {
		if preset.Name == accent {
			return appearance{mode, accent}, true
		}
	}
	if len(accent) == 7 && accent[0] == '#' {
		if _, err := hex.DecodeString(accent[1:]); err == nil {
			return appearance{mode, strings.ToLower(accent)}, true
		}
	}
	return defaultAppearance, false
}

// Relative luminance of sRGB, used to keep user-picked accents readable.
func luminance(rgb []byte) float64 {
	channel := func(b byte) float64 {
		v := float64(b) / 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+.055)/1.055, 2.4)
	}
	return .2126*channel(rgb[0]) + .7152*channel(rgb[1]) + .0722*channel(rgb[2])
}

func (a appearance) colors(light bool) accentRoles {
	for _, p := range accentPresets {
		if a.Accent == p.Name {
			if light {
				return p.Light
			}
			return p.Dark
		}
	}
	// Nudge custom accents only as far as necessary for 4.5:1 on the
	// least contrasting neutral surface, including the selection background.
	rgb, _ := hex.DecodeString(a.Accent[1:])
	out := accentPresets[0].Dark
	if light {
		out = accentPresets[0].Light
	}
	soft, _ := hex.DecodeString(out.Soft[1:])
	target := luminance(soft) + .05
	for {
		value := luminance(rgb) + .05
		if (light && target/value >= 4.5) || (!light && value/target >= 4.5) {
			break
		}
		for i, v := range rgb {
			if light && v > 0 {
				rgb[i] = v - v/16 - 1
			} else if !light && v < 255 {
				rgb[i] = v + (255-v)/16 + 1
			}
		}
	}
	out.Accent = "#" + hex.EncodeToString(rgb)
	return out
}

func (q *rq) appearancePath() string {
	// The paired Sol proxy removes Cookie and Set-Cookie. Scope owner choices
	// to the authenticated device using the existing device-bound form MAC.
	return filepath.Join(q.f.root, "forge", "appearance-"+q.f.mac("appearance:"+q.csrf))
}

func (q *rq) savedAppearance() appearance {
	var key string
	if q.sol {
		if q.f.isOwner(q.p) {
			b, _ := os.ReadFile(q.appearancePath())
			key = string(b)
		}
	} else if c, err := q.r.Cookie("gitbox_appearance"); err == nil {
		key = c.Value
	}
	a, _ := parseAppearance(key)
	return a
}

func (q *rq) saveAppearance(a appearance, reset bool) error {
	if q.sol {
		if err := q.f.needOwner(q.p); err != nil {
			return err
		}
		q.f.writes.RLock()
		defer q.f.writes.RUnlock()
		if reset {
			err := os.Remove(q.appearancePath())
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		return writeFileAtomic(q.appearancePath(), []byte(a.key()), 0600)
	}
	age := 365 * 24 * 60 * 60
	if reset {
		age = -1
	}
	http.SetCookie(q.w, &http.Cookie{Name: "gitbox_appearance", Value: a.key(), MaxAge: age, Path: "/", HttpOnly: true, Secure: q.r.TLS != nil || q.f.secure(), SameSite: http.SameSiteStrictMode})
	return nil
}

func (f *Forge) appearancePage(q *rq) {
	if q.sol && !f.isOwner(q.p) {
		q.fail(fail("forbidden", "Appearance is available to the device owner."))
		return
	}
	a := q.savedAppearance()
	view := map[string]any{"Title": "Appearance", "Choice": a, "Presets": accentPresets}
	switch q.r.Method {
	case http.MethodGet, http.MethodHead:
	case http.MethodPost:
		q.r.Body = http.MaxBytesReader(q.w, q.r.Body, 4096)
		if !q.post() {
			return
		}
		op := q.form("op")
		if op == "reset" {
			a = defaultAppearance
		} else {
			accent := q.form("accent")
			custom := accent == "custom"
			if custom {
				accent = q.form("custom")
			}
			var valid bool
			a, valid = parseAppearance(q.form("mode") + "." + accent)
			if !valid || custom != strings.HasPrefix(accent, "#") {
				q.fail(fail("bad_request", "Choose a theme and an accent or a six-digit hex color."))
				return
			}
		}
		switch op {
		case "preview":
			view["Choice"], view["AppearancePreview"] = a, a.key()
		case "save", "reset":
			if err := q.saveAppearance(a, op == "reset"); err != nil {
				q.fail(err)
				return
			}
			q.redirect("/-/appearance")
			return
		default:
			q.fail(fail("bad_request", "Unknown appearance action."))
			return
		}
	default:
		q.w.Header().Set("Allow", "GET, HEAD, POST")
		http.Error(q.w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q.render(200, "appearance", view)
}

func (f *Forge) appearanceCSS(q *rq) {
	if q.r.Method != http.MethodGet && q.r.Method != http.MethodHead {
		q.w.Header().Set("Allow", "GET, HEAD")
		http.Error(q.w, "Method not allowed", 405)
		return
	}
	a := q.savedAppearance()
	if preview, ok := parseAppearance(q.r.URL.Query().Get("preview")); ok {
		a = preview
	}
	q.w.Header().Set("Content-Type", "text/css; charset=utf-8")
	q.w.Header().Set("Cache-Control", "private, no-store")
	palette := func(light bool) {
		roles := a.colors(light)
		if light {
			fmt.Fprint(q.w, ":root{color-scheme:light;--canvas:#f7f7f5;--surface:#fff;--fill:#f0f0ee;--line:#e1e1de;--text:#20201f;--muted:#60605c;--boundary:#81817d;--danger:#b02331;--del:#fcebed;--add:#e1f3e8;--success:#156239;")
		} else {
			fmt.Fprint(q.w, ":root{color-scheme:dark;--canvas:#101010;--surface:#191919;--fill:#242424;--line:#323232;--text:#f3f3f1;--muted:#afafab;--boundary:#80807d;--danger:#ff9da7;--del:#3c1f25;--add:#15342a;--success:#7cd9aa;")
		}
		fmt.Fprintf(q.w, "--accent:%s;--on-accent:%s;--soft:%s;}\n", roles.Accent, roles.On, roles.Soft)
	}
	palette(a.Mode == "light")
	if a.Mode == "system" {
		fmt.Fprint(q.w, "@media(prefers-color-scheme:light){")
		palette(true)
		fmt.Fprint(q.w, "}\n")
	}
	if q.r.URL.Query().Get("editor") == "1" {
		css, _ := uiFS.ReadFile("ui/appearance.css")
		q.w.Write(css)
	}
}
