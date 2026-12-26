package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

func (c Config) validateReadOnly(main string) error {
	if c.PublicReadOnlyAddr == "" && c.PublicReadOnlyURL == "" {
		return nil
	}
	a, err := netip.ParseAddrPort(c.PublicReadOnlyAddr)
	if err != nil || !a.Addr().IsLoopback() || a.Port() == 0 || a.Addr().Zone() != "" || !validatePublicOrigin(c.PublicReadOnlyURL) || !strings.HasPrefix(c.PublicReadOnlyURL, "https://") {
		return errors.New("set both -public-http to a loopback address and port and -public-url to an HTTPS origin, or clear both")
	}
	if main != "" {
		_, port, err := net.SplitHostPort(main)
		p, perr := strconv.ParseUint(port, 10, 16)
		if err != nil || perr != nil || p == uint64(a.Port()) {
			return errors.New("use a different port for public read-only traffic")
		}
	}
	return nil
}

// Bind synchronously. Never silently fall back to serving the full handler
// through the port reserved for a public tunnel.
func (f *Forge) startPublicReadOnly(ctx context.Context, main string) error {
	if err := f.cfg.validateReadOnly(main); err != nil {
		return err
	}
	if f.cfg.PublicReadOnlyAddr == "" {
		return nil
	}
	ln, err := net.Listen("tcp", f.cfg.PublicReadOnlyAddr)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: f.publicReadOnlyHandler(f.cfg.PublicReadOnlyURL), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, WriteTimeout: 10 * time.Minute, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 64 << 10}
	f.publicBound.Store(true)
	go func() { <-ctx.Done(); server.Close() }()
	go func() {
		defer f.publicBound.Store(false)
		if err := server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("ritbox: public read-only listener stopped: %v", err)
		}
	}()
	return nil
}
