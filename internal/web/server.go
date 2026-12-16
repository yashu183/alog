// Package web serves alog's local web view: the timeline of a project's
// history (read-only) and the memory graph (which the user can manage).
//
// It listens on 127.0.0.1 only and rejects requests whose Host isn't this
// server, so a web page can't reach it through DNS rebinding. Writes are POSTs
// to the graph API, and each needs this run's token in the X-Alog-Token
// header, a JSON body, and (when the browser sends one) this server's Origin.
// The token is served only to same-origin pages, so another site can neither
// read it nor send the header without a CORS preflight this server never
// answers. The page renders all recorded text as text, never HTML.
package web

import (
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"alog/internal/engine"
	"alog/internal/history"
	"alog/internal/index"
	"alog/internal/record"
	"alog/internal/shadow"
)

//go:embed static
var static embed.FS

// Server is the web view of one project (or none) and the user's memory graphs.
type Server struct {
	// Eng is the project's history. Nil outside a project: then only the
	// memory graphs are served.
	Eng *engine.Engine
	// Home is alog's own directory, holding the ideation spaces.
	Home string

	port  string // set by Listen, for the Host check
	token string // set by Listen, required on every POST
}

// Listen binds 127.0.0.1:port (0 picks a free port) and returns the listener.
func (s *Server) Listen(port int) (net.Listener, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	_, s.port, _ = net.SplitHostPort(ln.Addr().String())
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		ln.Close()
		return nil, err
	}
	s.token = hex.EncodeToString(b)
	return ln, nil
}

// maxBody bounds a POST body: node text, not files.
const maxBody = 256 << 10

// Handler is the HTTP handler with all routes and protections.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	files, _ := fs.Sub(static, "static")
	mux.Handle("GET /", pages(files))
	mux.HandleFunc("GET /api/log", s.apiLog)
	mux.HandleFunc("GET /api/show/{ref}", s.apiShow)
	mux.HandleFunc("GET /api/patch/{ref}", s.apiPatch)
	mux.HandleFunc("GET /api/search", s.apiSearch)
	mux.HandleFunc("GET /api/why", s.apiWhy)
	mux.HandleFunc("GET /api/session", s.apiSession)
	s.graphRoutes(mux)
	return s.guard(mux)
}

func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if s.port != "" && host != "127.0.0.1:"+s.port && host != "localhost:"+s.port {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead:
		case http.MethodPost:
			if err := s.checkWrite(r); err != nil {
				fail(w, err, http.StatusForbidden)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// checkWrite lets a POST through only from this server's own page.
func (s *Server) checkWrite(r *http.Request) error {
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		return errors.New("read-only")
	}
	if s.token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Alog-Token")), []byte(s.token)) != 1 {
		return errors.New("missing or wrong token: reload the page")
	}
	if o := r.Header.Get("Origin"); o != "" && o != "http://127.0.0.1:"+s.port && o != "http://localhost:"+s.port {
		return errors.New("cross-origin write refused")
	}
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		return errors.New("writes take a JSON body")
	}
	return nil
}

// apiSession tells the page what this server shows, and the write token.
func (s *Server) apiSession(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"token": s.token, "timeline": s.Eng != nil}
	if s.Eng != nil {
		out["project"] = s.Eng.Store.Root
		out["name"] = filepath.Base(s.Eng.Store.Root)
	}
	reply(w, out)
}

// noProject answers timeline requests when no project is open.
func (s *Server) noProject(w http.ResponseWriter) bool {
	if s.Eng == nil {
		fail(w, errors.New("alog web was started outside a project, so there's no timeline: only memory graphs"), http.StatusNotFound)
		return true
	}
	return false
}

func (s *Server) index() (*index.Index, error) {
	return index.Load(s.Eng.Repo, s.Eng.Store.Dir())
}

func (s *Server) apiLog(w http.ResponseWriter, r *http.Request) {
	if s.noProject(w) {
		return
	}
	idx, err := s.index()
	if err != nil {
		fail(w, err, http.StatusInternalServerError)
		return
	}
	reply(w, map[string]any{
		"project": s.Eng.Store.Root,
		"name":    filepath.Base(s.Eng.Store.Root),
		"items":   idx.Items,
	})
}

func (s *Server) apiShow(w http.ResponseWriter, r *http.Request) {
	if s.noProject(w) {
		return
	}
	e, n, err := history.Resolve(s.Eng.Repo, r.PathValue("ref"))
	if err != nil {
		fail(w, err, http.StatusNotFound)
		return
	}
	t, err := history.Load(s.Eng.Store, e, n)
	if err != nil {
		fail(w, err, http.StatusInternalServerError)
		return
	}
	patch := ""
	if n.Kind != record.Baseline {
		if patch, err = s.Eng.Repo.Patch(e.Hash, false); err != nil {
			fail(w, err, http.StatusInternalServerError)
			return
		}
		const maxPatch = 400_000
		if len(patch) > maxPatch {
			patch = strings.ToValidUTF8(patch[:maxPatch], "") + "\n… diff cut at 400 KB (see `alog show " + e.Hash[:7] + "`)\n"
		}
	}
	reply(w, map[string]any{"turn": t, "patch": patch})
}

// apiPatch serves a snapshot's diff as a .patch file (applies with git apply,
// paths relative to the project root).
func (s *Server) apiPatch(w http.ResponseWriter, r *http.Request) {
	if s.noProject(w) {
		return
	}
	e, n, err := history.Resolve(s.Eng.Repo, r.PathValue("ref"))
	if err != nil {
		fail(w, err, http.StatusNotFound)
		return
	}
	if n.Kind == record.Baseline {
		fail(w, errors.New("the baseline has no diff: it is the whole project"), http.StatusBadRequest)
		return
	}
	patch, err := s.Eng.Repo.Patch(e.Hash, false)
	if err != nil {
		fail(w, err, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/x-diff; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="alog-%s.patch"`, e.Hash[:7]))
	_, _ = w.Write([]byte(patch))
}

func (s *Server) apiSearch(w http.ResponseWriter, r *http.Request) {
	if s.noProject(w) {
		return
	}
	q := index.ParseQuery(r.URL.Query().Get("q"))
	if q.Empty() {
		reply(w, map[string]any{"hits": []index.Hit{}, "words": []string{}})
		return
	}
	idx, err := s.index()
	if err != nil {
		fail(w, err, http.StatusInternalServerError)
		return
	}
	hits := idx.Search(q, 200)
	if hits == nil {
		hits = []index.Hit{}
	}
	reply(w, map[string]any{"hits": hits, "words": q.Words})
}

func (s *Server) apiWhy(w http.ResponseWriter, r *http.Request) {
	if s.noProject(w) {
		return
	}
	file, start, end, err := history.ParseFileSpec(r.URL.Query().Get("spec"))
	if err != nil || file == "" {
		fail(w, errors.New("give a file, file:line or file:start-end"), http.StatusBadRequest)
		return
	}
	// Paths are relative to the project root here, never the server's cwd.
	rel, err := history.ProjectPath(s.Eng.Store.Root, filepath.Join(s.Eng.Store.Root, filepath.FromSlash(file)))
	if err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	if start == 0 {
		entries, err := s.Eng.Repo.LogWith(shadow.LogOptions{Paths: []string{rel}})
		if err != nil {
			fail(w, err, http.StatusInternalServerError)
			return
		}
		items := make([]index.Item, len(entries))
		for i, e := range entries {
			items[i] = index.Item{Hash: e.Hash, Date: e.Date, Files: e.Files, Note: record.Parse(e.Note)}
		}
		reply(w, map[string]any{"path": rel, "history": items})
		return
	}
	origins, err := history.Why(s.Eng.Repo, rel, start, end)
	if err != nil {
		if strings.Contains(err.Error(), "no such path") || strings.Contains(err.Error(), "no such file") {
			fail(w, fmt.Errorf("%s isn't in alog's history yet", rel), http.StatusNotFound)
			return
		}
		fail(w, err, http.StatusBadRequest)
		return
	}
	reply(w, map[string]any{"path": rel, "origins": origins})
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error, code int) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

// pages serves the static files, and the page itself for the app's paths
// (/g/…, /s/…, /q/…, /why/…), which the page routes in the browser.
func pages(files fs.FS) http.Handler {
	static := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/g" || strings.HasPrefix(p, "/g/") || strings.HasPrefix(p, "/s/") || strings.HasPrefix(p, "/q/") || strings.HasPrefix(p, "/why/") {
			index, err := fs.ReadFile(files, "index.html")
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write(index)
			return
		}
		static.ServeHTTP(w, r)
	})
}
