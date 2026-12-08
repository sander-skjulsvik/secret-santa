// Package web serves the site.
package web

import (
	"embed"
	"fmt"
	"html/template"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/textproto"
	"net/url"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/sander-skjulsvik/secret-santa/internal/draw"
	"github.com/sander-skjulsvik/secret-santa/internal/store"
)

//go:embed templates/*.html static/style.css static/autosave.js
var assets embed.FS

const maxFormBytes = 64 << 10

// Config configures the server.
type Config struct {
	// BaseURL is where the site is served, used to build participants' links.
	BaseURL string
	// AdminHeader names the request header that carries the logged-in
	// username. The reverse proxy must set it on /admin and remove it
	// everywhere else.
	AdminHeader string
	// Admins are the usernames allowed on /admin.
	Admins []string
	Logger *slog.Logger
	// Rand makes draws. Nil means draw.SecureRand for each draw; tests set it
	// to get the same draw every time.
	Rand func() *rand.Rand
}

// Server is the web application.
type Server struct {
	cfg       Config
	base      string
	store     *store.Store
	log       *slog.Logger
	pages     map[string]*template.Template
	handler   http.Handler
	routeList []route
}

type access int

const (
	// accessPublic needs nothing.
	accessPublic access = iota
	// accessLink needs a valid personal link token in the path. The handler
	// looks it up.
	accessLink
	// accessAdmin needs an admin username in the admin header.
	accessAdmin
)

// route is one entry in the table of everything the app serves. Every route
// states its access level here, and the tests walk this table, so a new
// route can't be forgotten.
type route struct {
	pattern string
	access  access
	handler http.HandlerFunc
}

func (s *Server) routes() []route {
	return []route{
		{pattern: "GET /healthz", access: accessPublic, handler: s.healthz},
		{pattern: "GET /static/style.css", access: accessPublic, handler: staticFile("static/style.css", "text/css; charset=utf-8")},
		{pattern: "GET /static/autosave.js", access: accessPublic, handler: staticFile("static/autosave.js", "text/javascript; charset=utf-8")},
		{pattern: "GET /{$}", access: accessPublic, handler: s.home},

		{pattern: "GET /p/{token}", access: accessLink, handler: s.participantPage},
		{pattern: "POST /p/{token}/reveal", access: accessLink, handler: s.reveal},

		{pattern: "GET /admin", access: accessAdmin, handler: s.adminHome},
		{pattern: "POST /admin/draws", access: accessAdmin, handler: s.adminCreateDraw},
		{pattern: "GET /admin/draws/{id}", access: accessAdmin, handler: s.adminDraw},
		{pattern: "POST /admin/draws/{id}/details", access: accessAdmin, handler: s.adminUpdateDraw},
		{pattern: "POST /admin/draws/{id}/delete", access: accessAdmin, handler: s.adminDeleteDraw},
		{pattern: "POST /admin/draws/{id}/participants", access: accessAdmin, handler: s.adminAddParticipant},
		{pattern: "POST /admin/draws/{id}/participants/{pid}/delete", access: accessAdmin, handler: s.adminRemoveParticipant},
		{pattern: "POST /admin/draws/{id}/participants/{pid}/partner", access: accessAdmin, handler: s.adminSetPartner},
		{pattern: "POST /admin/draws/{id}/participants/{pid}/link", access: accessAdmin, handler: s.adminReplaceLink},
		{pattern: "POST /admin/draws/{id}/links", access: accessAdmin, handler: s.adminMakeLinks},
		{pattern: "POST /admin/draws/{id}/draw", access: accessAdmin, handler: s.adminRunDraw},
		{pattern: "POST /admin/draws/{id}/undo", access: accessAdmin, handler: s.adminUndoDraw},
	}
}

// New builds the server.
func New(cfg Config, st *store.Store) (*Server, error) {
	base, err := url.Parse(cfg.BaseURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, fmt.Errorf("base URL %q must be an absolute http(s) URL", cfg.BaseURL)
	}
	if cfg.AdminHeader == "" {
		return nil, fmt.Errorf("no admin header configured")
	}
	if len(cfg.Admins) == 0 || slices.Contains(cfg.Admins, "") {
		return nil, fmt.Errorf("no admins configured, or an empty name among them")
	}
	cfg.AdminHeader = textproto.CanonicalMIMEHeaderKey(cfg.AdminHeader)
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Rand == nil {
		cfg.Rand = draw.SecureRand
	}
	pages, err := parsePages()
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:   cfg,
		base:  strings.TrimRight(base.String(), "/"),
		store: st,
		log:   cfg.Logger,
		pages: pages,
	}

	mux := http.NewServeMux()
	s.routeList = s.routes()
	for _, rt := range s.routeList {
		mux.Handle(rt.pattern, s.guard(rt))
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.renderError(w, r, http.StatusNotFound, "That page doesn't exist.")
	})

	// Refuses cross-site form posts, so another site can't make the
	// organiser's browser press buttons on /admin.
	csrf := http.NewCrossOriginProtection()
	csrf.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.renderError(w, r, http.StatusForbidden, "That form was sent from another site, so it was refused.")
	}))
	s.handler = s.logRequests(s.recoverPanics(securityHeaders(csrf.Handler(mux))))
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

// guard enforces a route's access level and limits the request body.
func (s *Server) guard(rt route) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
		if rt.access == accessAdmin && !s.isAdmin(r) {
			s.renderError(w, r, http.StatusForbidden, "This page is only for the organiser.")
			return
		}
		rt.handler(w, r)
	})
}

// isAdmin trusts the admin header. That's safe only because the reverse
// proxy sets it on /admin after logging the user in, and removes it from
// every other request.
func (s *Server) isAdmin(r *http.Request) bool {
	values := r.Header.Values(s.cfg.AdminHeader)
	return len(values) == 1 && slices.Contains(s.cfg.Admins, values[0])
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		// Scripts only from the app's own files, never inline, so injected
		// markup can't run code.
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		// Links carry a secret, so they must never leak to another site.
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Robots-Tag", "noindex, nofollow")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// logRequests logs the route pattern, never the path: paths hold link
// tokens.
func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		if r.Pattern == "GET /healthz" {
			return
		}
		pattern := r.Pattern
		if pattern == "" || pattern == "/" {
			pattern = "(no route)"
		}
		s.log.Info("request", "method", r.Method, "route", pattern, "status", sw.status,
			"duration_ms", time.Since(start).Milliseconds())
	})
}

func (s *Server) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.log.Error("panic", "route", r.Pattern, "value", fmt.Sprint(v), "stack", string(debug.Stack()))
				s.renderError(w, r, http.StatusInternalServerError, "Something went wrong.")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func staticFile(name, contentType string) http.HandlerFunc {
	body, err := assets.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.Write(body)
	}
}

func parsePages() (map[string]*template.Template, error) {
	funcs := template.FuncMap{
		"date": func(t time.Time) string { return t.Local().Format("2 Jan 2006 15:04") },
	}
	names, err := assets.ReadDir("templates")
	if err != nil {
		return nil, err
	}
	pages := map[string]*template.Template{}
	for _, e := range names {
		name := e.Name()
		if name == "layout.html" {
			continue
		}
		t, err := template.New("layout.html").Funcs(funcs).ParseFS(assets, "templates/layout.html", "templates/"+name)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", name, err)
		}
		pages[strings.TrimSuffix(name, ".html")] = t
	}
	return pages, nil
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, page string, data any) {
	t, ok := s.pages[page]
	if !ok {
		panic("no page " + page)
	}
	var b strings.Builder
	if err := t.Execute(&b, data); err != nil {
		s.log.Error("render", "page", page, "err", err)
		http.Error(w, "Something went wrong.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write([]byte(b.String()))
}

type errorPage struct {
	Message string
}

func (s *Server) renderError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	s.render(w, r, status, "error", errorPage{Message: msg})
}
