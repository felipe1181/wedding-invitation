package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed web
var webFiles embed.FS

type server struct {
	cfg          config
	store        *store
	static       fs.FS
	assets       map[string]string // file name -> content hash
	pages        map[string]*template.Template
	turnstileURL string
	now          func() time.Time

	generalLimit, staticLimit, rsvpLimit, loginLimit, accountLimit *limiter
}

const maxBody = 64 << 10

func newServer(cfg config, st *store) (*server, error) {
	static, err := fs.Sub(webFiles, "web/static")
	if err != nil {
		return nil, err
	}
	s := &server{
		cfg: cfg, store: st, static: static, turnstileURL: turnstileURL, now: time.Now,
		assets: map[string]string{}, pages: map[string]*template.Template{},
		generalLimit: newLimiter(120, time.Minute),
		staticLimit:  newLimiter(600, time.Minute),
		rsvpLimit:    newLimiter(12, 10*time.Minute),
		loginLimit:   newLimiter(8, 15*time.Minute),
		accountLimit: newLimiter(30, 15*time.Minute),
	}
	err = fs.WalkDir(static, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(static, name)
		sum := sha256.Sum256(b)
		s.assets[name] = hex.EncodeToString(sum[:6])
		return err
	})
	if err != nil {
		return nil, err
	}
	funcs := template.FuncMap{"asset": func(name string) string { return "/static/" + name + "?v=" + s.assets[name] }}
	for page, files := range map[string][]string{
		"invitation": {"invitation.html", "arch.html", "rsvp.html"},
		"message":    {"message.html"},
		"login":      {"login.html"},
		"admin":      {"admin.html"},
	} {
		for i := range files {
			files[i] = "web/templates/" + files[i]
		}
		t, err := template.New(path.Base(files[0])).Funcs(funcs).ParseFS(webFiles, files...)
		if err != nil {
			return nil, err
		}
		s.pages[page] = t
	}
	return s, nil
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /static/", s.serveStatic)
	mux.HandleFunc("GET /music/{file}", s.serveMusic)
	mux.HandleFunc("GET /photo/{file}", s.servePhoto)
	mux.HandleFunc("GET /robots.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("User-agent: *\nDisallow: /\n"))
	})

	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		s.message(w, r, http.StatusOK, "Convite de casamento", "Para abrir o seu convite, use o link que você recebeu dos noivos.")
	})
	mux.HandleFunc("GET /i/{token}", s.showInvitation)
	mux.HandleFunc("POST /i/{token}", s.saveRSVP)

	mux.HandleFunc("GET /admin/login", s.showLogin)
	mux.HandleFunc("POST /admin/login", s.login)
	mux.HandleFunc("GET /admin/password", s.showPassword)
	mux.HandleFunc("POST /admin/password", s.setPassword)

	admin := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, s.requireAdmin(h)) }
	admin("GET /admin", s.showGuests)
	admin("GET /admin/buffet", s.showBuffet)
	admin("GET /admin/settings", s.showSettings)
	admin("POST /admin/settings", s.saveSettings)
	admin("POST /admin/music", s.uploadMusic)
	admin("POST /admin/music/delete", s.deleteMusic)
	admin("POST /admin/music/options", s.musicOptions)
	admin("POST /admin/photo", s.uploadPhoto)
	admin("POST /admin/photo/focus", s.focusPhoto)
	admin("POST /admin/photo/delete", s.deletePhoto)
	admin("POST /admin/verses", s.addVerse)
	admin("POST /admin/verses/{id}", s.saveVerse)
	admin("POST /admin/verses/{id}/delete", s.deleteVerse)
	admin("POST /admin/logout", s.logout)
	admin("POST /admin/groups", s.addGroup)
	admin("POST /admin/groups/{id}/name", s.renameGroup)
	admin("POST /admin/groups/{id}/guests", s.addGuest)
	admin("POST /admin/groups/{id}/delete", s.deleteEntry("group"))
	admin("POST /admin/groups/{id}/restore", s.restoreEntry("group"))
	admin("POST /admin/guests/{id}/answer", s.setAnswer)
	admin("POST /admin/guests/{id}/message", s.setMessage)
	admin("POST /admin/guests/{id}/delete", s.deleteEntry("guest"))
	admin("POST /admin/guests/{id}/restore", s.restoreEntry("guest"))

	mux.HandleFunc("/", s.notFound)

	// Rejects cross-origin form posts (CSRF) using Sec-Fetch-Site and Origin.
	csrf := http.NewCrossOriginProtection()
	csrf.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slog.Warn("cross-origin request blocked", "ip", s.clientIP(r))
		s.message(w, r, http.StatusForbidden, "Não foi possível enviar", "Abra a página de novo e tente outra vez.")
	}))

	app := s.limit(csrf.Handler(limitBody(mux)))
	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", s.health) // before rate limiting: Fly checks it often
	root.Handle("/", s.logRequests(s.securityHeaders(s.recoverPanics(app))))
	return root
}

func (s *server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Write([]byte("ok"))
}

func (s *server) serveStatic(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/static/")
	hash, ok := s.assets[name]
	if !ok {
		s.notFound(w, r)
		return
	}
	if r.URL.Query().Get("v") == hash {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=86400")
	}
	w.Header().Set("ETag", `"`+hash+`"`)
	http.ServeFileFS(w, r, s.static, name)
}

func (s *server) render(w http.ResponseWriter, r *http.Request, status int, page, name string, data any) {
	var buf bytes.Buffer
	t := s.pages[page]
	if name == "" {
		name = t.Name()
	}
	if err := t.ExecuteTemplate(&buf, name, data); err != nil {
		slog.Error("render", "page", page, "error", err)
		http.Error(w, "Erro interno", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	buf.WriteTo(w)
}

func (s *server) message(w http.ResponseWriter, r *http.Request, status int, title, text string) {
	s.render(w, r, status, "message", "", map[string]string{"Title": title, "Text": text})
}

func (s *server) notFound(w http.ResponseWriter, r *http.Request) {
	s.message(w, r, http.StatusNotFound, "Página não encontrada", "Confira se o link está completo ou peça um novo aos noivos.")
}

func (s *server) fail(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("request failed", "error", err)
	s.message(w, r, http.StatusInternalServerError, "Algo deu errado", "Tente de novo em alguns minutos.")
}

func (s *server) tooMany(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Retry-After", "60")
	s.message(w, r, http.StatusTooManyRequests, "Muitas tentativas", "Espere um pouco e tente de novo.")
}

// ---------- middleware ----------

func (s *server) limit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l := s.generalLimit
		for _, files := range []string{"/static/", "/music/", "/photo/"} {
			if strings.HasPrefix(r.URL.Path, files) {
				l = s.staticLimit
			}
		}
		if !l.Allow(s.clientIP(r)) {
			s.tooMany(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := int64(maxBody)
		switch r.URL.Path { // both are read only after the login check
		case "/admin/music":
			limit += maxMusic
		case "/admin/photo":
			limit += maxPhoto
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		next.ServeHTTP(w, r)
	})
}

func (s *server) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				slog.Error("panic", "value", v)
				s.message(w, r, http.StatusInternalServerError, "Algo deu errado", "Tente de novo em alguns minutos.")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (s *server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		p := r.URL.Path
		if strings.HasPrefix(p, "/static/") && rec.status < 400 {
			return
		}
		if strings.HasPrefix(p, "/i/") { // the token is a credential, never log it
			p = "/i/[redacted]"
		}
		slog.Info("request", "method", r.Method, "path", p, "status", max(rec.status, 200), "ms", time.Since(start).Milliseconds(), "ip", s.clientIP(r))
	})
}

func (s *server) housekeeping(ctx context.Context) {
	tick := time.NewTicker(10 * time.Minute)
	defer tick.Stop()
	for {
		if err := s.store.Purge(ctx); err != nil && ctx.Err() == nil {
			slog.Error("purge", "error", err)
		}
		for _, l := range []*limiter{s.generalLimit, s.staticLimit, s.rsvpLimit, s.loginLimit, s.accountLimit} {
			l.Sweep()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
