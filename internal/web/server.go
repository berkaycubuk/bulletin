// Package web serves the optional browser UI: a daily "newspaper" digest,
// a reader, feed management, and the discovery inbox.
package web

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/berkaycubuk/bulletin/internal/runner"
	"github.com/berkaycubuk/bulletin/internal/store"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static/*
var staticFS embed.FS

// Config configures the web server.
type Config struct {
	Addr string
	Open bool
}

// server holds shared state for handlers.
type server struct {
	st   *store.Store
	tmpl map[string]*template.Template
}

// Serve starts the HTTP server and blocks until the context is cancelled
// (e.g. Ctrl+C). It runs a background refresh loop while serving.
func Serve(ctx context.Context, st *store.Store, cfg Config) error {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	srv := &server{st: st}
	if err := srv.parseTemplates(); err != nil {
		return err
	}

	mux := http.NewServeMux()
	srv.routes(mux)

	httpSrv := &http.Server{Addr: cfg.Addr, Handler: mux}

	go srv.refreshLoop(ctx)

	url := "http://" + cfg.Addr + "/"
	fmt.Printf("Bulletin web UI on %s  (Ctrl+C to stop)\n", url)
	if cfg.Open {
		openBrowser(url)
	}

	errCh := make(chan error, 1)
	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return httpSrv.Shutdown(shutCtx)
	case err := <-errCh:
		return err
	}
}

// refreshLoop fetches feeds and runs discovery on a timer while the UI is up.
func (s *server) refreshLoop(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := runner.Refresh(ctx, s.st, runner.Options{Discover: true}); err != nil {
				log.Println("background refresh:", err)
			}
		}
	}
}

func (s *server) parseTemplates() error {
	pages := []string{"newspaper", "reader", "video", "article", "feeds", "discover"}
	funcs := template.FuncMap{
		"safeHTML": func(s string) template.HTML { return template.HTML(s) },
	}
	s.tmpl = make(map[string]*template.Template, len(pages))
	for _, p := range pages {
		t, err := template.New("base").Funcs(funcs).ParseFS(templateFS,
			"templates/base.html", "templates/"+p+".html")
		if err != nil {
			return fmt.Errorf("parse template %s: %w", p, err)
		}
		s.tmpl[p] = t
	}
	return nil
}

func openBrowser(url string) {
	var cmd string
	var args []string
	switch runtime.GOOS {
	case "darwin":
		cmd = "open"
	case "windows":
		cmd, args = "cmd", []string{"/c", "start"}
	default:
		cmd = "xdg-open"
	}
	args = append(args, url)
	_ = exec.Command(cmd, args...).Start()
}
