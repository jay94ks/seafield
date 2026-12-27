// SPDX-License-Identifier: Apache-2.0

// Package daemon runs the web: its own data file, the UI and API listeners
// and the sfcd client. sfc-web (container) and sfwd (host daemon) share it.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/jay94ks/seafield/apps/sfc-web/ui"
	"github.com/jay94ks/seafield/internal/web/acme"
	"github.com/jay94ks/seafield/internal/web/ai"
	"github.com/jay94ks/seafield/internal/web/dns"
	"github.com/jay94ks/seafield/internal/web/provlog"
	"github.com/jay94ks/seafield/internal/web/seal"
	"github.com/jay94ks/seafield/internal/web/server"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
	"github.com/jay94ks/seafield/internal/webd"
)

// Options is what differs between the programs that run the web.
type Options struct {
	// ControlSocket, when set, serves this daemon's local commands
	// (backup) to its own user and root.
	ControlSocket string
	// LeaseSocket, when set, is sfcd's socket for sfwd (internal/webd):
	// sfwd keeps one ask open there so sfcd knows it runs.
	LeaseSocket string
}

// Run serves the web until SIGINT, SIGTERM or a listener's failure.
func Run(cfg server.Config, opt Options, log *slog.Logger) error {
	client, err := newClient(cfg)
	if err != nil {
		return err
	}
	if ok, err := store.ApplyRestore(cfg.DBPath(), cfg.RestorePath(), time.Now()); err != nil {
		return err
	} else if ok {
		log.Warn("restored web data from the staged backup; the previous file was kept beside it")
	}
	st, err := store.Open(cfg.DBPath())
	if err != nil {
		return err
	}
	defer st.Close()

	box, err := openSeal(cfg, log)
	if err != nil {
		return err
	}

	var static fs.FS = ui.FS()
	if cfg.StaticDir != "" {
		static = os.DirFS(cfg.StaticDir)
	}
	// provider diagnostic log: off until an administrator turns it on
	plog, err := provlog.Open(filepath.Join(cfg.DataDir, "logs"), provlog.Options{})
	if err != nil {
		return err
	}
	defer plog.Close()
	// Certificate authorities (the fake CA is a test double only).
	cas := &acme.Registry{}
	for _, c := range acme.LetsEncrypt(plog) {
		cas.Register(c)
	}
	proxies, err := cfg.TrustedProxyNets()
	if err != nil {
		return err
	}
	hide, err := cfg.AIHideModels()
	if err != nil {
		return err
	}
	// The sfwd package runs beside other servers' sfwd: one writes. The
	// container web (no lease socket) is alone.
	var writer *webd.Writer
	var hold func(context.Context) (context.Context, context.CancelFunc, bool)
	if opt.LeaseSocket != "" {
		writer = &webd.Writer{Socket: opt.LeaseSocket, Logf: func(format string, a ...any) { log.Warn(fmt.Sprintf(format, a...)) }}
		hold = writer.Hold
	}

	srv := server.New(server.Options{
		Writer:         hold,
		AI:             ai.Endpoints{ClaudeURL: cfg.AIClaudeURL, OpenAIURL: cfg.AIOpenAIURL},
		AIHideModels:   hide,
		Client:         client,
		Store:          st,
		Static:         static,
		TrustedProxies: proxies,
		LoginTTL:       cfg.LoginTimeout,
		OpRetention:    cfg.OpRetention,
		Logger:         log,
		Seal:           box,
		DataDir:        cfg.DataDir,
		Version:        buildinfo.Version(),
		DBPath:         cfg.DBPath(),
		SealKeySource:  cfg.SealKeySource(),
		Socket:         cfg.Socket,
		DNS:            dns.NewRegistry(plog),
		ACME:           cas,
		ProviderLog:    plog,
		ACMEHTTP01:     cfg.ACMEListen != "",
		ACMEAdvertise:  cfg.ACMEAdvertiseAddress(),
	})

	if opt.ControlSocket != "" {
		closeControl, err := serveControl(opt.ControlSocket, st, log)
		if err != nil {
			return fmt.Errorf("control socket %s: %w", opt.ControlSocket, err)
		}
		defer closeControl()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan struct{})
	if writer != nil {
		st.SetGate(writerGate(writer))
		go writer.Run(ctx)
		go recordWriter(ctx, writer, st, log)
	}
	go func() { srv.Run(ctx); close(done) }()
	if opt.LeaseSocket != "" {
		go webd.Keep(ctx, opt.LeaseSocket, buildinfo.Version(), 2*time.Second, func(format string, a ...any) { log.Warn(fmt.Sprintf(format, a...)) })
	}

	hs := &http.Server{Addr: cfg.Listen, Handler: srv, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.Listen, "socket", cfg.Socket, "tls", cfg.TLSCert != "")
		if cfg.TLSCert != "" {
			errc <- hs.ListenAndServeTLS(cfg.TLSCert, cfg.TLSKey)
		} else {
			errc <- hs.ListenAndServe()
		}
	}()
	if cfg.ACMEListen != "" {
		// plain HTTP: ingress forwards /.well-known/acme-challenge/ here
		as := &http.Server{Addr: cfg.ACMEListen, Handler: srv.ACMEHandler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute}
		go func() {
			log.Info("ACME HTTP-01 responder listening", "addr", cfg.ACMEListen)
			if err := as.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				errc <- fmt.Errorf("acme-listen: %w", err)
			}
		}()
		defer as.Close()
	}
	if cfg.DirectListen != "" {
		// sfcd's node.yaml port: no proxy in front is trusted
		ds := &http.Server{Addr: cfg.DirectListen, Handler: srv.DirectHandler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
		go func() {
			log.Info("direct listener", "addr", cfg.DirectListen)
			if err := ds.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				errc <- fmt.Errorf("direct-listen: %w", err)
			}
		}()
		defer ds.Close()
	}
	select {
	case err := <-errc:
		stop()
		<-done
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = hs.Shutdown(sctx)
	<-done
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

// openSeal opens the sealed secret folder. A missing or wrong key is not
// fatal: the box reports why and the features that need it stay off. A key
// of the wrong format is a configuration error.
func openSeal(cfg server.Config, log *slog.Logger) (*seal.Box, error) {
	text, err := cfg.ReadSealKey()
	if err != nil {
		return nil, err
	}
	nextText, err := cfg.ReadSealKeyNext()
	if err != nil {
		return nil, err
	}
	os.Unsetenv("SFC_WEB_SEAL_KEY")
	os.Unsetenv("SFC_WEB_SEAL_KEY_NEXT")
	key, err := seal.ParseKey(text)
	if err != nil {
		return nil, err
	}
	next, err := seal.ParseKey(nextText)
	if err != nil {
		return nil, fmt.Errorf("SFC_WEB_SEAL_KEY_NEXT: %w", err)
	}
	if len(next) > 0 && len(key) == 0 {
		return nil, errors.New("SFC_WEB_SEAL_KEY_NEXT needs SFC_WEB_SEAL_KEY (the current key)")
	}
	box, err := seal.OpenRekey(cfg.SecretsDir(), key, next)
	if err != nil {
		return nil, err
	}
	if len(next) > 0 && box.Ready() {
		log.Warn("sealed files are now sealed with SFC_WEB_SEAL_KEY_NEXT; make it SFC_WEB_SEAL_KEY and remove the old key")
	}
	if st, reason := box.Status(); st != seal.StateReady {
		log.Warn("sealed storage unavailable; AI, external DNS, ACME and notification keys are off", "state", st, "reason", reason)
	}
	return box, nil
}

// newClient opens the real sfcd adapter for the pinned node behind the
// socket. The fake adapter in internal/web/sfc is a test double only.
func newClient(cfg server.Config) (sfc.Client, error) {
	cluster, err := cfg.ClusterKey()
	if err != nil {
		return nil, err
	}
	key, err := cfg.NodeIdentityKey()
	if err != nil {
		return nil, err
	}
	return sfc.NewReal(sfc.RealConfig{Socket: cfg.Socket, Cluster: cluster, Node: cfg.Node, NodeKey: key})
}

// writerGate refuses a write while this server is not the writer.
func writerGate(w *webd.Writer) func() error {
	return func() error {
		ok, _, _, node, reason := w.Allowed()
		switch {
		case ok:
			return nil
		case node != "":
			return fmt.Errorf("the web data is written on %s", node)
		case reason == "":
			reason = "no answer yet"
		}
		return errors.New(reason)
	}
}

// recordWriter writes each new writer number into the web data.
func recordWriter(ctx context.Context, w *webd.Writer, st *store.Store, log *slog.Logger) {
	var term, seq uint64
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if ok, nextTerm, nextSeq, _, _ := w.Allowed(); ok && nextSeq != 0 && (nextTerm != term || nextSeq != seq) {
			if err := st.PutWriterNumber(nextTerm, nextSeq); err != nil {
				log.Warn("record the writer number", "err", err)
				continue
			}
			term, seq = nextTerm, nextSeq
		}
	}
}
