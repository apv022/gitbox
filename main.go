// Command ritbox is a private-by-default Git forge. Run by a Sol node it serves the owner's
// devices over Sol (actions, Git streams and the web UI) and, if configured, its own web and
// HTTPS Git listener for everyone else. "ritbox serve" runs that listener without Sol, and the
// other subcommands administer, back up and restore a data folder. Run as git-remote-sol it is
// the client side of Git over Sol.
package main

import (
	"context"
	"crypto/tls"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/apv022/sol/sdk/go/sol"
)

//go:embed app.json
var manifest []byte

var valid = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._-]{0,79}$")

// gitEnv keeps the user's and system Git config away from repository operations.
func gitEnv() []string {
	return []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_NO_REPLACE_OBJECTS=1"}
}

func solCaller(r *http.Request) sol.Caller { return sol.CallerOf(r) }

// solHandler is what the Sol daemon talks to: owner actions, Git streams from dialing peers,
// and the web UI at the app's origin. The daemon sets the caller headers.
func (f *Forge) solHandler() http.Handler {
	m, err := sol.ParseManifest(manifest)
	if err != nil {
		panic(err)
	}
	a := sol.NewActions(m)
	f.registerActions(a, m)
	if miss := a.Missing(); len(miss) > 0 {
		panic(fmt.Sprintf("actions without handlers: %v", miss))
	}
	mux := http.NewServeMux()
	mux.Handle("/_sol/actions/", a)
	mux.HandleFunc("/git/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/git/")
		if sol.IsStream(r) || strings.HasPrefix(rest, "upload-pack/") || strings.HasPrefix(rest, "receive-pack/") {
			f.acceptStream(w, r)
			return
		}
		f.solWeb(w, r) // pages of a repository called "git"
	})
	mux.HandleFunc("/", f.solWeb)
	return mux
}

// listen serves the public handler on addr, with TLS when a certificate is configured.
func (f *Forge) listen(ctx context.Context, addr string) error {
	srv := &http.Server{
		Handler:           f.publicHandler(),
		ReadHeaderTimeout: 20 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	f.mainBound.Store(true)
	defer f.mainBound.Store(false)
	log.Printf("ritbox: web and HTTPS Git on %s (%s)", ln.Addr(), cmp(displayRemote(f.cfg.PublicURL, false), "no public URL set"))
	if f.cfg.TLSCert != "" {
		srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		err = srv.ServeTLS(ln, f.cfg.TLSCert, f.cfg.TLSKey)
	} else {
		err = srv.Serve(ln)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func main() {
	log.SetFlags(0)
	if filepath.Base(os.Args[0]) == helperName {
		os.Exit(helperMain(os.Args[1:]))
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case hookArg:
			os.Exit(preReceive(os.Getenv("RITBOX_POLICY"), os.Stdin, os.Stderr))
		case "discover", "connect", "serve", "admin", "backup", "restore", "verify", "import-meta", "help", "-h", "--help":
			os.Exit(cli(os.Args[1], os.Args[2:]))
		}
	}
	runSol()
}

// runSol is the app as a Sol node starts it.
func runSol() {
	api, err := sol.FromEnv()
	if err != nil {
		log.Fatal(err)
	}
	os.Unsetenv("SOL_APP_TOKEN")
	root := os.Getenv("SOL_APP_DATA")
	if !filepath.IsAbs(root) {
		log.Fatal("missing absolute SOL_APP_DATA")
	}
	f, err := openForge(root)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	identityCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	if self, err := api.WhoAmI(identityCtx); err == nil {
		f.hostDevice = self.Device.Name
	}
	cancel()
	if err := f.startPublicReadOnly(ctx, f.cfg.HTTPAddr); err != nil {
		log.Printf("ritbox: public read-only listener disabled: %v", err)
	} else if f.cfg.HTTPAddr != "" {
		go func() {
			if err := f.listen(ctx, f.cfg.HTTPAddr); err != nil {
				log.Printf("ritbox: public listener stopped: %v", err)
			}
		}()
	}
	if err := sol.Serve(ctx, api, f.solHandler()); err != nil {
		log.Fatal(err)
	}
}

const usage = `ritbox: a Git forge for a Sol node

  ritbox discover -peer DEVICE [-service gitbox-web]   print paired route (no secret)
  ritbox connect -repo NAME (-peer DEVICE | -route ROUTE) [-clone DIR] [-branch NAME] [-remote origin] [-dry-run]
                 read owner-issued Git runner grant JSON from stdin; configure Git only, never push
  ritbox serve   -data DIR [-http ADDR] [-url URL] [-public-http LOOPBACK:PORT -public-url HTTPS_ORIGIN]
  ritbox admin   -data DIR <command> [-n] ...        owner commands, run on the host itself
      config   [-http ADDR] [-url URL] [-public-http LOOPBACK:PORT -public-url HTTPS_ORIGIN] [-site NAME] [-sol-remote URL] [-tls-cert F -tls-key F]
      token    [-user NAME] -name NAME [-write] [-days N] [-repos a,b]
      create   -name NAME [-public] [-description TEXT]
      invite   -name REPO -role reader|writer|admin [-user NAME] [-days N]
      member   -name REPO -user NAME -role none|reader|writer|admin
      user     -user NAME [-disable|-enable] [-sol-person ID] [-email ADDR]
      import   -name NAME -source URL|PATH          mirror a repository (read-only until detached)
      sync     -name NAME [-prune]
      list
      runner-grant -name REPO -user USER   issue seven-day Git-only writer token
      ci-enroll -name REPO           create one short-lived runner token (local only)
      ci-revoke -name REPO           revoke the runner and cancel active jobs
  ritbox backup  -data DIR -out FILE                  consistent snapshot (keep it private)
  ritbox restore -in FILE -data NEWDIR                unpack into an empty folder and verify
  ritbox verify  -data DIR [-backup FILE]             fsck every repository; compare with a backup
  ritbox import-meta -data DIR -name REPO -from github|forgejo -api URL -repo OWNER/NAME [-n] [-strict]
                                                      copy issues, pull requests and releases

Admin commands change the data folder directly; a running ritbox picks the change up.
-n makes an admin command a dry run.
`

func cli(cmd string, args []string) int {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	data := fs.String("data", "", "data folder")
	switch cmd {
	case "discover", "connect":
		if err := setupRemote(cmd, args); err != nil {
			log.Print(err)
			return 1
		}
		return 0
	case "help", "-h", "--help":
		fmt.Print(usage)
		return 0
	case "serve":
		addr := fs.String("http", "", "listen address (default: config, else 127.0.0.1:8080)")
		pub := fs.String("url", "", "main URL override")
		readAddr := fs.String("public-http", "", "public read-only loopback address")
		readURL := fs.String("public-url", "", "public read-only HTTPS origin")
		if fs.Parse(args) != nil {
			return 2
		}
		f := mustOpen(*data)
		if *pub != "" {
			if !validatePublicOrigin(*pub) {
				log.Print("use an HTTP(S) origin without credentials, path, query or fragment")
				return 2
			}
			f.cfg.PublicURL = strings.TrimSuffix(*pub, "/")
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if *readAddr != "" || *readURL != "" {
			f.cfg.PublicReadOnlyAddr, f.cfg.PublicReadOnlyURL = *readAddr, strings.TrimSuffix(*readURL, "/")
		}
		bind := cmp(*addr, cmp(f.cfg.HTTPAddr, "127.0.0.1:8080"))
		if err := f.startPublicReadOnly(ctx, bind); err != nil {
			log.Print(err)
			return 1
		}
		if err := f.listen(ctx, bind); err != nil {
			log.Print(err)
			return 1
		}
		return 0
	case "backup":
		out := fs.String("out", "", "backup file to write")
		if fs.Parse(args) != nil || *out == "" {
			fmt.Fprint(os.Stderr, usage)
			return 2
		}
		f := mustOpen(*data)
		m, err := f.backupFile(context.Background(), *out)
		if err != nil {
			log.Print(err)
			return 1
		}
		fmt.Printf("wrote %s: %d repositories, %d forge and release files\n", *out, len(m.Refs), len(m.Files))
		return 0
	case "restore":
		in := fs.String("in", "", "backup file")
		if fs.Parse(args) != nil || *in == "" || *data == "" {
			fmt.Fprint(os.Stderr, usage)
			return 2
		}
		fh, err := os.Open(*in)
		if err != nil {
			log.Print(err)
			return 1
		}
		defer fh.Close()
		abs, _ := filepath.Abs(*data)
		_, rep, err := restore(context.Background(), fh, abs)
		if err != nil {
			log.Print(err)
			return 1
		}
		return printReport(rep)
	case "verify":
		bk := fs.String("backup", "", "backup file to compare with")
		if fs.Parse(args) != nil {
			return 2
		}
		f := mustOpen(*data)
		var m *backupManifest
		if *bk != "" {
			var err error
			if m, err = readBackupManifest(*bk); err != nil {
				log.Print(err)
				return 1
			}
		}
		return printReport(f.verify(context.Background(), m))
	case "import-meta":
		name := fs.String("name", "", "repository here")
		from := fs.String("from", "github", "github or forgejo")
		api := fs.String("api", "", "API base, e.g. https://api.github.com or https://codeberg.org/api/v1")
		src := fs.String("repo", "", "OWNER/NAME at the source")
		limit := fs.Int("limit", 200, "most issues and pull requests to copy")
		dry := fs.Bool("n", false, "rehearse and verify transfers without applying metadata")
		strict := fs.Bool("strict", false, "do not apply incomplete supported metadata")
		if fs.Parse(args) != nil || *name == "" || *src == "" || *api == "" {
			fmt.Fprint(os.Stderr, usage)
			return 2
		}
		f := mustOpen(*data)
		rep, err := f.importMeta(context.Background(), owner(), *name, metaSource{Kind: *from, API: *api, Repo: *src, Token: os.Getenv("RITBOX_IMPORT_TOKEN"), Limit: *limit, DryRun: *dry, Strict: *strict})
		if rep != nil {
			b, _ := json.MarshalIndent(rep, "", " ")
			fmt.Println(string(b))
		}
		if err != nil {
			log.Print(err)
			return 1
		}
		return 0
	case "admin":
		if fs.Parse(args) != nil || fs.NArg() == 0 {
			fmt.Fprint(os.Stderr, usage)
			return 2
		}
		f := mustOpen(*data)
		out, err := f.adminCommand(fs.Arg(0), fs.Args()[1:])
		if err != nil {
			log.Print(err)
			return 1
		}
		b, _ := json.MarshalIndent(out, "", " ")
		fmt.Println(string(b))
		return 0
	}
	return 2
}

func owner() principal { return principal{Owner: true, Write: true, Via: "cli"} }

func mustOpen(dir string) *Forge {
	if dir == "" {
		log.Fatal("-data is required")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		log.Fatal(err)
	}
	f, err := openForge(abs)
	if err != nil {
		log.Fatal(err)
	}
	return f
}

func printReport(rep *verifyReport) int {
	b, _ := json.MarshalIndent(rep, "", " ")
	fmt.Println(string(b))
	if !rep.OK() {
		return 1
	}
	return 0
}

// adminCommand runs one owner command against the data folder.
func (f *Forge) adminCommand(cmd string, args []string) (any, error) {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	dry := fs.Bool("n", false, "dry run")
	name := fs.String("name", "", "repository or token name")
	user := fs.String("user", "", "account")
	role := fs.String("role", "", "role")
	days := fs.Int("days", 0, "days valid")
	ctx := context.Background()
	p := owner()
	switch cmd {
	case "runner-grant":
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		token, err := f.grantRunner(p, *name, *user, *dry)
		if err != nil || *dry {
			return map[string]any{"dry_run": *dry, "repository": *name, "user": *user}, err
		}
		return map[string]string{"user": *user, "token": token, "repository": *name}, nil
	case "ci-enroll":
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		token, err := f.ciGrant(p, *name, *dry)
		if err != nil {
			return nil, err
		}
		if *dry {
			return map[string]any{"dry_run": true, "repository": *name}, nil
		}
		return map[string]string{"repository": *name, "runner_token": token}, nil
	case "ci-revoke":
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if err := f.ciRevoke(p, *name, *dry); err != nil {
			return nil, err
		}
		return map[string]any{"repository": *name, "dry_run": *dry}, nil
	case "list":
		return f.visibleRepos(p, ""), nil
	case "config":
		httpAddr := fs.String("http", f.cfg.HTTPAddr, "")
		pub := fs.String("url", f.cfg.PublicURL, "")
		readAddr := fs.String("public-http", f.cfg.PublicReadOnlyAddr, "public read-only loopback address")
		readURL := fs.String("public-url", f.cfg.PublicReadOnlyURL, "public read-only HTTPS origin")
		site := fs.String("site", f.cfg.SiteName, "")
		solRemote := fs.String("sol-remote", f.cfg.SolRemote, "")
		cert := fs.String("tls-cert", f.cfg.TLSCert, "")
		key := fs.String("tls-key", f.cfg.TLSKey, "")
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		c := f.cfg
		c.HTTPAddr, c.PublicURL, c.SiteName, c.SolRemote, c.TLSCert, c.TLSKey = *httpAddr, strings.TrimSuffix(*pub, "/"), *site, *solRemote, *cert, *key
		c.PublicReadOnlyAddr, c.PublicReadOnlyURL = *readAddr, strings.TrimSuffix(*readURL, "/")
		if err := c.validateReadOnly(c.HTTPAddr); err != nil {
			return nil, err
		}
		if (c.TLSCert == "") != (c.TLSKey == "") {
			return nil, errors.New("give both -tls-cert and -tls-key, or neither")
		}
		if (c.PublicURL != "" && !validatePublicOrigin(c.PublicURL)) || (c.SolRemote != "" && displayRemote(c.SolRemote, true) == "") {
			return nil, errors.New("use HTTP(S) for -url and sol:// for -sol-remote, without credentials, queries or fragments")
		}
		if *dry {
			return c, nil
		}
		b, _ := json.MarshalIndent(c, "", " ")
		return c, writeFileAtomic(filepath.Join(f.root, "forge", "config.json"), b, 0o600)
	case "token":
		write := fs.Bool("write", false, "")
		repos := fs.String("repos", "", "")
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		var rs []string
		if *repos != "" {
			rs = strings.Split(*repos, ",")
		}
		t, err := f.newToken(p, *user, *name, *write, rs, *days, *dry)
		if err != nil || *dry {
			return map[string]any{"dry_run": *dry}, err
		}
		return map[string]string{"user": cmp(*user, f.ownerName()), "token": t}, nil
	case "create":
		public := fs.Bool("public", false, "")
		desc := fs.String("description", "", "")
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		return map[string]any{"dry_run": *dry, "name": *name, "visibility": visibility(*public)}, f.createRepo(ctx, p, *name, *desc, *public, *dry)
	case "invite":
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		r, ok := parseRole(*role)
		if !ok {
			return nil, errors.New("-role must be reader, writer or admin")
		}
		code, err := f.invite(p, *name, r, *user, *days, *dry)
		return map[string]any{"dry_run": *dry, "code": code}, err
	case "member":
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		r, ok := parseRole(*role)
		if !ok && *role != "none" {
			return nil, errors.New("-role must be none, reader, writer or admin")
		}
		return map[string]any{"dry_run": *dry}, f.setMember(p, *name, *user, r, *dry)
	case "user":
		disable := fs.Bool("disable", false, "")
		enable := fs.Bool("enable", false, "")
		person := fs.String("sol-person", "", "")
		email := fs.String("email", "", "")
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		var d *bool
		if *disable || *enable {
			v := *disable
			d = &v
		}
		var sp, em *string
		fs.Visit(func(fl *flag.Flag) {
			switch fl.Name {
			case "sol-person":
				sp = person
			case "email":
				em = email
			}
		})
		return map[string]any{"dry_run": *dry}, f.setUser(p, *user, d, sp, em, *dry)
	case "import":
		source := fs.String("source", "", "")
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		return map[string]any{"dry_run": *dry, "name": *name}, f.importMirror(ctx, p, *name, *source, *dry)
	case "sync":
		prune := fs.Bool("prune", false, "")
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		return map[string]any{"dry_run": *dry, "name": *name}, f.syncMirror(ctx, p, *name, *prune, *dry)
	}
	return nil, fmt.Errorf("unknown admin command %q", cmd)
}
