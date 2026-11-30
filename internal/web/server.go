// Package web serves a local, read-only timeline of alog's history.
//
// It listens on 127.0.0.1 only, answers only GET requests, and rejects
// requests whose Host isn't this server (so a web page can't reach it through
// DNS rebinding). The page renders all recorded text as text, never HTML.
package web

import (
	"embed"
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

// Server is the web view of one project.
type Server struct {
	Eng  *engine.Engine
	port string // set by Listen, for the Host check
}

// Listen binds 127.0.0.1:port (0 picks a free port) and returns the listener.
func (s *Server) Listen(port int) (net.Listener, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	_, s.port, _ = net.SplitHostPort(ln.Addr().String())
	return ln, nil
}

// Handler is the HTTP handler with all routes and protections.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	files, _ := fs.Sub(static, "static")
	mux.Handle("GET /", http.FileServerFS(files))
	mux.HandleFunc("GET /api/log", s.apiLog)
	mux.HandleFunc("GET /api/show/{ref}", s.apiShow)
	mux.HandleFunc("GET /api/patch/{ref}", s.apiPatch)
	mux.HandleFunc("GET /api/search", s.apiSearch)
	mux.HandleFunc("GET /api/why", s.apiWhy)
	return s.guard(mux)
}

func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if s.port != "" && host != "127.0.0.1:"+s.port && host != "localhost:"+s.port {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "read-only", http.StatusMethodNotAllowed)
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

func (s *Server) index() (*index.Index, error) {
	return index.Load(s.Eng.Repo, s.Eng.Store.Dir())
}

func (s *Server) apiLog(w http.ResponseWriter, r *http.Request) {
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
