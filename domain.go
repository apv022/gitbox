package main

import (
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// A configured remote is a root HTTP(S) origin, never a URL template.
// Keep blank settings for Sol-only installations and local test listeners.
func validatePublicOrigin(raw string) bool {
	if raw == "" {
		return true
	}
	if !(strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://")) || strings.ContainsAny(raw, "?#%'") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.HasSuffix(u.Host, ":") || (u.Path != "" && u.Path != "/") {
		return false
	}
	if s := u.Port(); s != "" {
		port, err := strconv.ParseUint(s, 10, 16)
		if err != nil || port == 0 || strconv.FormatUint(port, 10) != s {
			return false
		}
	}
	h := u.Hostname()
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.Is6() == strings.HasPrefix(u.Host, "[")
	}
	if strings.HasPrefix(u.Host, "[") || len(h) > 253 {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// Domain policy is evaluated before routing, including raw files, smart Git
// and LFS. Host, origin and cookie policy never come from forwarded fields.
func acceptDomain(w http.ResponseWriter, r *http.Request, origin string, smartGit bool) bool {
	for key := range r.Header {
		k := strings.ToLower(key)
		if strings.HasPrefix(k, "sol-") || strings.HasPrefix(k, "x-forwarded-") || k == "forwarded" || k == "x-real-ip" {
			delete(r.Header, key)
		}
	}
	if !validatePublicOrigin(origin) {
		http.Error(w, "invalid public origin configuration", http.StatusServiceUnavailable)
		return false
	}
	secure := r.TLS != nil || strings.HasPrefix(origin, "https://")
	scheme := "http://"
	if secure {
		scheme = "https://"
	}
	if strings.HasPrefix(origin, "https://") {
		// Only a reverse proxy on this host can terminate TLS for this listener.
		addr, err := netip.ParseAddrPort(r.RemoteAddr)
		loopback := err == nil && addr.Addr().IsLoopback()
		if r.TLS == nil && !loopback {
			http.Error(w, "HTTPS required", http.StatusForbidden)
			return false
		}
		public := strings.TrimSuffix(origin, "/")
		if !sameOrigin(public, scheme+r.Host) {
			// The same loopback listener can supply smart Git to a paired Solnet
			// service on its private name. No browser sessions or web UI here.
			if !smartGit || !loopback || r.TLS != nil || !privateGitHost(r.Host) || len(r.Header.Values("Origin")) != 0 || len(r.Header.Values("Sec-Fetch-Site")) != 0 {
				http.Error(w, "unrecognized host", http.StatusMisdirectedRequest)
				return false
			}
		}
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
		// Non-browser Git clients normally send neither field. Browser forms
		// must also pass the existing account/device-bound CSRF token check.
		site := r.Header.Values("Sec-Fetch-Site")
		origins := r.Header.Values("Origin")
		if len(site) > 1 || len(site) == 1 && site[0] != "same-origin" && site[0] != "none" ||
			len(origins) > 1 || len(origins) == 1 && !sameOrigin(origins[0], scheme+r.Host) {
			http.Error(w, "cross-origin write refused", http.StatusForbidden)
			return false
		}
	}
	return true
}

func sameOrigin(a, b string) bool {
	normalize := func(v string) string {
		v = strings.ToLower(v)
		switch {
		case strings.HasPrefix(v, "https://"):
			return strings.TrimSuffix(v, ":443")
		case strings.HasPrefix(v, "http://"):
			return strings.TrimSuffix(v, ":80")
		}
		return v
	}
	return normalize(a) == normalize(b)
}

func privateGitHost(host string) bool {
	u, err := url.Parse("http://" + host)
	return err == nil && u.Port() != "" && strings.HasSuffix(u.Hostname(), ".sol") && u.Host == host && validatePublicOrigin("http://"+host)
}

// Form parsing must not spool arbitrary multipart bodies to disk. Only a
// repository writer uploading a release file needs the larger allowance.
func (f *Forge) limitWebForm(w http.ResponseWriter, r *http.Request, p principal) bool {
	if r.Method != http.MethodPost {
		return true
	}
	limit := int64(2 << 20)
	if repo, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/"), "/release/upload"); ok && validRepo(repo) && f.role(p, repo) >= RoleWrite {
		limit += f.cfg.MaxAsset
	}
	if r.ContentLength > limit {
		http.Error(w, "form too large", http.StatusRequestEntityTooLarge)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	return true
}
