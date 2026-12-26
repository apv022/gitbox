package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

//go:embed ui
var uiFS embed.FS

var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"short": func(s string) string { return s[:min(10, len(s))] },
	"date":  func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") },
	"q":     url.QueryEscape,
	"role":  func(r Role) string { return r.String() },
	"size":  humanSize,
	"lines": diffLines,
	"join":  strings.Join,
	"dir": func(p string) string {
		d := path.Dir(p)
		if d == "." {
			return ""
		}
		return d
	},
	"add":      func(a, b int) int { return a + b },
	"crumbs":   crumbs,
	"markdown": renderMarkdown,
	"markdownFile": func(p string) bool {
		switch strings.ToLower(path.Ext(p)) {
		case ".md", ".markdown":
			return true
		}
		return false
	},
}).ParseFS(uiFS, "ui/*.html"))

type session struct {
	id      string
	p       principal
	expires time.Time
}

const sessionCookie = "ritbox_session"
const preCookie = "ritbox_pre"

func (f *Forge) session(r *http.Request) *session {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil
	}
	f.smu.Lock()
	s := f.sessions[c.Value]
	f.smu.Unlock()
	if s == nil || f.now().After(s.expires) {
		return nil
	}
	// Validate and read the same state snapshot, including changes from admin commands.
	f.lock()
	defer f.mu.Unlock()
	t := f.st.Tokens[s.p.Token]
	if t == nil || t.Revoked || !f.now().Before(t.Expires) {
		return nil
	}
	u := f.st.Users[t.User]
	if u == nil || u.Disabled {
		return nil
	}
	p := principal{User: t.User, Via: "session", Token: t.ID, Write: t.Write, Repos: t.Repos}
	return &session{id: s.id, p: p, expires: s.expires}
}

func (f *Forge) startSession(w http.ResponseWriter, r *http.Request, p principal) {
	b := make([]byte, 32)
	rand.Read(b)
	id := hex.EncodeToString(b)
	f.smu.Lock()
	for k, s := range f.sessions {
		if f.now().After(s.expires) {
			delete(f.sessions, k)
		}
	}
	f.sessions[id] = &session{id: id, p: p, expires: f.now().Add(12 * time.Hour)}
	f.smu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: id, Path: "/", HttpOnly: true, Secure: r.TLS != nil || f.secure(), SameSite: http.SameSiteStrictMode, MaxAge: 12 * 3600})
}

func (f *Forge) endSession(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		f.smu.Lock()
		delete(f.sessions, c.Value)
		f.smu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: r.TLS != nil || f.secure(), SameSite: http.SameSiteStrictMode})
}

func (f *Forge) secure() bool { return strings.HasPrefix(f.cfg.PublicURL, "https://") }

func (f *Forge) mac(s string) string {
	m := hmac.New(sha256.New, f.secret)
	m.Write([]byte(s))
	return hex.EncodeToString(m.Sum(nil))[:32]
}

// rq is one web request.
type rq struct {
	f    *Forge
	w    http.ResponseWriter
	r    *http.Request
	p    principal
	csrf string
	sol  bool
}

func (q *rq) ctx() context.Context { return q.r.Context() }

func setHeaders(h http.Header) {
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cache-Control", "private, no-store")
}

// publicHandler is the forge's own listener: web pages and HTTPS Git for everyone, with
// accounts and tokens. Sol caller headers mean nothing here.
func (f *Forge) publicHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setHeaders(w.Header())
		m := gitPath.FindStringSubmatch(r.URL.Path)
		if !acceptDomain(w, r, f.cfg.PublicURL, m != nil) {
			return
		}
		if f.rawFile(w, r) {
			return
		}
		if f.serveLFS(w, r) {
			return
		}
		if m != nil {
			// A browser session is not a credential for Git RPCs.
			r.Header.Del("Cookie")
		}
		p, sess, err := f.webPrincipal(r)
		if m != nil {
			if err != nil {
				challenge(w, f.cfg.SiteName)
				return
			}
			f.serveGitHTTP(w, r, p, m)
			return
		}
		if err != nil {
			challenge(w, f.cfg.SiteName)
			return
		}
		if !f.limitWebForm(w, r, p) {
			return
		}
		q := &rq{f: f, w: w, r: r, p: p}
		if sess != nil {
			q.csrf = f.mac("s:" + sess.id)
		} else if p.anonymous() {
			c, err := r.Cookie(preCookie)
			if err != nil || len(c.Value) != 32 {
				b := make([]byte, 16)
				rand.Read(b)
				c = &http.Cookie{Name: preCookie, Value: hex.EncodeToString(b), Path: "/", HttpOnly: true, Secure: r.TLS != nil || f.secure(), SameSite: http.SameSiteStrictMode}
				http.SetCookie(w, c)
			}
			q.csrf = f.mac("p:" + c.Value)
		}
		f.route(q)
	})
}

// solWeb serves the same pages inside Sol, where the daemon has already identified the caller
// (Sol-Self for the owner's devices).
func (f *Forge) solWeb(w http.ResponseWriter, r *http.Request) {
	if f.rawFile(w, r) {
		return
	}
	c := solCaller(r)
	// A form issued to a contact or agent must not authorize an owner POST.
	csrf := f.mac(fmt.Sprintf("sol:%t:%q:%q:%q", c.Self, c.Person, c.Device, c.Agent))
	q := &rq{f: f, w: w, r: r, p: f.solPrincipal(c), csrf: csrf, sol: true}
	setHeaders(w.Header())
	w.Header().Del("Content-Security-Policy") // the Sol host sets its own
	f.route(q)
}

func (q *rq) render(status int, page string, data map[string]any) {
	if data == nil {
		data = map[string]any{}
	}
	// Older admin config writes persisted the default brand. Keep the
	// operator's config intact so a rollback sees the original settings.
	site := q.f.cfg.SiteName
	if site == "Ritbox" {
		site = "Gitbox"
	}
	data["Site"] = site
	q.setView(page, data)
	data["CSRF"] = q.csrf
	data["Sol"] = q.sol
	data["Signed"] = !q.p.anonymous()
	data["Me"] = q.p.name()
	data["IsOwner"] = q.f.isOwner(q.p)
	if _, ok := data["Title"]; !ok {
		data["Title"] = site
	}
	q.w.Header().Set("Content-Type", "text/html; charset=utf-8")
	q.w.WriteHeader(status)
	if err := pages.ExecuteTemplate(q.w, page, data); err != nil {
		log.Printf("render %s: %v", page, err)
	}
}

func (q *rq) fail(err error) {
	status := httpStatus(err)
	msg := err.Error()
	if status == http.StatusInternalServerError {
		log.Printf("%s %s: %v", q.r.Method, q.r.URL.Path, err)
		msg = "something went wrong"
	}
	if status == http.StatusNotFound {
		msg = "Not found."
	}
	if status == http.StatusUnauthorized && q.p.anonymous() && !q.sol {
		q.render(status, "login", map[string]any{"Title": "Sign in", "Next": q.r.URL.RequestURI(), "Error": "Sign in to continue."})
		return
	}
	q.render(status, "error", map[string]any{"Title": http.StatusText(status), "Status": status, "Message": msg})
}

func (q *rq) redirect(to string) { http.Redirect(q.w, q.r, to, http.StatusSeeOther) }

// post checks the method and the form's CSRF token.
func (q *rq) post() bool {
	if q.r.Method != http.MethodPost {
		q.w.Header().Set("Allow", "POST")
		q.render(http.StatusMethodNotAllowed, "error", map[string]any{"Title": "Method not allowed", "Status": 405, "Message": "Use the form."})
		return false
	}
	if err := q.r.ParseMultipartForm(32 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		q.fail(fail("bad_request", "bad form"))
		return false
	}
	if q.csrf == "" || !hmac.Equal([]byte(q.r.PostFormValue("csrf")), []byte(q.csrf)) {
		q.fail(fail("forbidden", "the form expired; reload the page and try again"))
		return false
	}
	return true
}

func (q *rq) form(k string) string { return strings.TrimSpace(q.r.PostFormValue(k)) }

func (f *Forge) route(q *rq) {
	p := q.r.URL.Path
	if p == "/" {
		f.home(q)
		return
	}
	if rest, ok := strings.CutPrefix(p, "/-/"); ok {
		f.special(q, rest)
		return
	}
	parts := strings.SplitN(strings.TrimPrefix(p, "/"), "/", 2)
	repo := parts[0]
	sub := ""
	if len(parts) == 2 {
		sub = parts[1]
	}
	if !validRepo(repo) {
		q.fail(notFound)
		return
	}
	f.repoPage(q, repo, sub)
}

func (f *Forge) special(q *rq, rest string) {
	switch rest {
	case "mark.svg":
		b, _ := uiFS.ReadFile("ui/mark.svg")
		q.w.Header().Set("Content-Type", "image/svg+xml")
		q.w.Header().Set("Cache-Control", "max-age=3600")
		q.w.Write(b)
	case "appearance":
		f.appearancePage(q)
	case "appearance.css":
		f.appearanceCSS(q)
	case "style.css":
		b, _ := uiFS.ReadFile("ui/style.css")
		q.w.Header().Set("Content-Type", "text/css; charset=utf-8")
		q.w.Header().Set("Cache-Control", "max-age=3600")
		q.w.Write(b)
	case "login":
		f.login(q)
	case "logout":
		if q.post() {
			f.endSession(q.w, q.r)
			q.redirect("/")
		}
	case "invite":
		f.acceptPage(q)
	case "tokens":
		f.tokensPage(q)
	case "account":
		f.accountPage(q)
	case "new":
		f.newRepoPage(q)
	case "admin":
		f.adminPage(q)
	case "release-key":
		k, err := f.publicKey()
		if err != nil {
			q.fail(err)
			return
		}
		q.w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(q.w, "ML-DSA-87 %s\n", k)
	default:
		q.fail(notFound)
	}
}

func (f *Forge) home(q *rq) {
	search := q.r.URL.Query().Get("q")
	q.render(200, "home", map[string]any{"Repos": f.visibleRepos(q.p, search), "Query": search})
}

func (f *Forge) login(q *rq) {
	if q.sol {
		q.redirect("/")
		return
	}
	if q.r.Method == http.MethodGet {
		q.render(200, "login", map[string]any{"Title": "Sign in", "Next": q.r.URL.Query().Get("next")})
		return
	}
	if !q.post() {
		return
	}
	next := q.form("next")
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") {
		next = "/"
	}
	p, ok := f.checkToken(q.form("user"), q.form("token"))
	if !ok {
		q.render(http.StatusUnauthorized, "login", map[string]any{"Title": "Sign in", "Next": next, "Error": "That user name and token do not match an active token."})
		return
	}
	f.startSession(q.w, q.r, p)
	f.audit(p, "login", "", "token="+p.Token)
	q.redirect(next)
}

func (f *Forge) acceptPage(q *rq) {
	code := q.r.URL.Query().Get("code")
	if q.r.Method == http.MethodPost {
		if !q.post() {
			return
		}
		code = q.form("code")
		inv, _ := f.inviteInfo(code)
		user, token, err := f.acceptInvite(q.p, code, q.form("user"))
		if err != nil {
			q.render(httpStatus(err), "invite", map[string]any{"Title": "Invitation", "Code": code, "Invite": inv, "Error": err.Error()})
			return
		}
		if token != "" {
			p, _ := f.checkToken(user, token)
			if !q.sol {
				f.startSession(q.w, q.r, p)
			}
			q.render(200, "token", map[string]any{"Title": "Your token", "User": user, "Token": token, "Welcome": true, "Clone": f.cloneURL(inv.Repo)})
			return
		}
		q.redirect("/")
		return
	}
	inv, err := f.inviteInfo(code)
	if err != nil {
		q.render(404, "invite", map[string]any{"Title": "Invitation", "Error": err.Error()})
		return
	}
	q.render(200, "invite", map[string]any{"Title": "Invitation", "Code": code, "Invite": inv})
}

func (f *Forge) cloneURL(repo string) string {
	base := strings.TrimSuffix(f.cfg.PublicURL, "/")
	if base == "" {
		base = "https://<your host>"
	}
	return base + "/" + repo + ".git"
}

func (f *Forge) tokensPage(q *rq) {
	if err := needUser(q.p); err != nil || q.sol && q.p.User == "" && !q.p.Owner {
		q.fail(fail("unauthorized", "sign in first"))
		return
	}
	if q.r.Method == http.MethodPost {
		if !q.post() {
			return
		}
		if id := q.form("revoke"); id != "" {
			if err := f.revokeToken(q.p, id, false); err != nil {
				q.fail(err)
				return
			}
			q.redirect("/-/tokens")
			return
		}
		var repos []string
		for _, r := range strings.Fields(strings.ReplaceAll(q.form("repos"), ",", " ")) {
			repos = append(repos, r)
		}
		days, _ := strconv.Atoi(q.form("days"))
		user := q.p.User
		if f.isOwner(q.p) && q.form("user") != "" {
			user = q.form("user")
		}
		t, err := f.newToken(q.p, user, q.form("name"), q.form("write") == "on", repos, days, false)
		if err != nil {
			q.fail(err)
			return
		}
		q.render(200, "token", map[string]any{"Title": "New token", "User": cmp(user, f.ownerName()), "Token": t})
		return
	}
	q.render(200, "tokens", map[string]any{"Title": "Tokens", "Tokens": f.tokens(q.p), "Owner": f.isOwner(q.p)})
}

func (f *Forge) accountPage(q *rq) {
	if !q.p.fullAccount() && !q.p.anonymous() {
		q.fail(fail("forbidden", "sign in with full account access"))
		return
	}
	if q.p.User == "" {
		q.fail(fail("unauthorized", "sign in first"))
		return
	}
	if q.r.Method == http.MethodPost {
		if !q.post() {
			return
		}
		email := q.form("email")
		if err := f.setUser(q.p, q.p.User, nil, nil, &email, false); err != nil {
			q.fail(err)
			return
		}
		q.redirect("/-/account")
		return
	}
	var u User
	f.view(func(st *state) { u = *st.Users[q.p.User] })
	q.render(200, "account", map[string]any{"Title": "Account", "User": u})
}

func (f *Forge) newRepoPage(q *rq) {
	if err := f.needOwner(q.p); err != nil {
		q.fail(err)
		return
	}
	if q.r.Method == http.MethodPost {
		if !q.post() {
			return
		}
		name := q.form("name")
		if err := f.createRepo(q.ctx(), q.p, name, q.form("description"), q.form("visibility") == "public", false); err != nil {
			q.render(httpStatus(err), "new", map[string]any{"Title": "New repository", "Error": err.Error(), "Name": name})
			return
		}
		q.redirect("/" + name)
		return
	}
	q.render(200, "new", map[string]any{"Title": "New repository"})
}

type userRow struct {
	User
	Repos []string
}

func (f *Forge) adminPage(q *rq) {
	if err := f.needOwner(q.p); err != nil {
		q.fail(err)
		return
	}
	if q.r.Method == http.MethodPost {
		if !q.post() {
			return
		}
		var err error
		switch q.form("op") {
		case "disable", "enable":
			d := q.form("op") == "disable"
			err = f.setUser(q.p, q.form("user"), &d, nil, nil, false)
		case "link":
			s := q.form("person")
			err = f.setUser(q.p, q.form("user"), nil, &s, nil, false)
		case "import":
			err = f.importMirror(q.ctx(), q.p, q.form("name"), q.form("source"), false)
		case "sync":
			err = f.syncMirror(q.ctx(), q.p, q.form("name"), false, false)
		default:
			err = fail("bad_request", "unknown operation")
		}
		if err != nil {
			q.fail(err)
			return
		}
		q.redirect("/-/admin")
		return
	}
	var users []userRow
	f.view(func(st *state) {
		for _, u := range st.Users {
			row := userRow{User: *u}
			for name, m := range st.Repos {
				if r, ok := m.Members[u.Name]; ok {
					row.Repos = append(row.Repos, name+" ("+r.String()+")")
				}
			}
			users = append(users, row)
		}
	})
	sortBy(users, func(u userRow) string { return u.Name })
	q.render(200, "admin", map[string]any{"Title": "Administration", "Users": users, "Activity": f.activity("", 100)})
}

func sortBy[T any](s []T, key func(T) string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && key(s[j]) < key(s[j-1]); j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

type dline struct{ Class, Text string }

// diffLines marks each line of a unified diff for display. The +, - and @@ marks stay in the
// text, so the diff reads the same without colour.
func diffLines(d string) []dline {
	var out []dline
	for _, l := range strings.Split(strings.TrimRight(d, "\n"), "\n") {
		c := ""
		switch {
		case strings.HasPrefix(l, "diff --git"), strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"), strings.HasPrefix(l, "index "):
			c = "meta"
		case strings.HasPrefix(l, "@@"):
			c = "hunk"
		case strings.HasPrefix(l, "+"):
			c = "add"
		case strings.HasPrefix(l, "-"):
			c = "del"
		}
		out = append(out, dline{c, l})
	}
	return out
}

type crumb struct{ Name, Path string }

func crumbs(p string) []crumb {
	var out []crumb
	if p == "" {
		return nil
	}
	acc := ""
	for _, s := range strings.Split(p, "/") {
		acc = path.Join(acc, s)
		out = append(out, crumb{s, acc})
	}
	return out
}
