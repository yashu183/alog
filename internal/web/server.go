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
	"sort"
	"strconv"
	"strings"

	"alog/internal/capture"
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
	mux.HandleFunc("GET /api/projects", s.apiProjects)
	mux.HandleFunc("GET /api/show/{ref}", s.apiShow)
	mux.HandleFunc("GET /api/patch/{ref}", s.apiPatch)
	mux.HandleFunc("GET /api/search", s.apiSearch)
	mux.HandleFunc("GET /api/why", s.apiWhy)
	mux.HandleFunc("GET /api/session", s.apiSession)
	mux.HandleFunc("POST /api/rename", s.apiRename)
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

// projects are the projects with a timeline this server can show: its
// own first, then every folder alog keeps a decision graph for that
// records turns. Each appears once, by its root.
func (s *Server) projects() []*engine.Engine {
	var out []*engine.Engine
	seen := map[string]bool{}
	add := func(e *engine.Engine) {
		if e != nil && !seen[e.Store.Root] {
			seen[e.Store.Root] = true
			out = append(out, e)
		}
	}
	add(s.Eng)
	if s.Home != "" {
		var folders []string
		for _, f := range capture.FolderSpaces(s.Home) {
			folders = append(folders, f)
		}
		sort.Strings(folders)
		for _, f := range folders {
			if e, err := engine.Open(f); err == nil {
				add(e)
			}
		}
	}
	return out
}

// eng is the project a timeline request is for: the one its ?p= names
// (only a root from projects, never any other path), or this server's own.
// It answers the request itself when there's none.
func (s *Server) eng(w http.ResponseWriter, r *http.Request) (*engine.Engine, bool) {
	p := r.URL.Query().Get("p")
	if p == "" || (s.Eng != nil && p == s.Eng.Store.Root) {
		if s.Eng == nil {
			fail(w, errors.New("alog web was started outside a project, so there's no timeline: only memory graphs"), http.StatusNotFound)
			return nil, false
		}
		return s.Eng, true
	}
	for _, e := range s.projects() {
		if e.Store.Root == p {
			return e, true
		}
	}
	fail(w, errors.New("no alog timeline for that project"), http.StatusNotFound)
	return nil, false
}

func loadIndex(e *engine.Engine) (*index.Index, error) {
	return index.Load(e.Repo, e.Store.Dir())
}

// apiProjects lists the projects with a timeline, for the Timeline browser.
// They're all Claude Code (or other agent) work in a folder: the browser
// files them under Terminal.
func (s *Server) apiProjects(w http.ResponseWriter, r *http.Request) {
	out := []map[string]any{}
	given := s.loadNames().Projects
	for _, e := range s.projects() {
		name := filepath.Base(e.Store.Root)
		if n := given[e.Store.Root]; n != "" {
			name = n
		}
		p := map[string]any{"root": e.Store.Root, "name": name, "folder": filepath.Base(e.Store.Root), "current": e == s.Eng, "surfaces": []string{surfaceTerm}, "turns": 0, "sessions": 0}
		if idx, err := loadIndex(e); err == nil {
			sessions := map[string]bool{}
			for _, it := range idx.Items {
				if it.Note.Session != "" {
					sessions[it.Note.Session] = true
				}
			}
			p["turns"], p["sessions"] = len(idx.Items), len(sessions)
			if len(idx.Items) > 0 {
				p["last"] = idx.Items[0].Date
			}
		}
		out = append(out, p)
	}
	reply(w, map[string]any{"projects": out})
}

func (s *Server) apiLog(w http.ResponseWriter, r *http.Request) {
	eng, ok := s.eng(w, r)
	if !ok {
		return
	}
	idx, err := loadIndex(eng)
	if err != nil {
		fail(w, err, http.StatusInternalServerError)
		return
	}
	n := s.loadNames()
	name := filepath.Base(eng.Store.Root)
	if v := n.Projects[eng.Store.Root]; v != "" {
		name = v
	}
	reply(w, map[string]any{
		"project":  eng.Store.Root,
		"name":     name,
		"items":    idx.Items,
		"sessions": n.Sessions[eng.Store.Root], // the names given to sessions
	})
}

func (s *Server) apiShow(w http.ResponseWriter, r *http.Request) {
	eng, ok := s.eng(w, r)
	if !ok {
		return
	}
	e, n, err := history.Resolve(eng.Repo, r.PathValue("ref"))
	if err != nil {
		fail(w, err, http.StatusNotFound)
		return
	}
	t, err := history.Load(eng.Store, e, n)
	if err != nil {
		fail(w, err, http.StatusInternalServerError)
		return
	}
	patch := ""
	if n.Kind != record.Baseline {
		if patch, err = eng.Repo.Patch(e.Hash, false); err != nil {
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
	eng, ok := s.eng(w, r)
	if !ok {
		return
	}
	e, n, err := history.Resolve(eng.Repo, r.PathValue("ref"))
	if err != nil {
		fail(w, err, http.StatusNotFound)
		return
	}
	if n.Kind == record.Baseline {
		fail(w, errors.New("the baseline has no diff: it is the whole project"), http.StatusBadRequest)
		return
	}
	patch, err := eng.Repo.Patch(e.Hash, false)
	if err != nil {
		fail(w, err, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/x-diff; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="alog-%s.patch"`, e.Hash[:7]))
	_, _ = w.Write([]byte(patch))
}

func (s *Server) apiSearch(w http.ResponseWriter, r *http.Request) {
	eng, ok := s.eng(w, r)
	if !ok {
		return
	}
	q := index.ParseQuery(r.URL.Query().Get("q"))
	if q.Empty() {
		reply(w, map[string]any{"hits": []index.Hit{}, "words": []string{}})
		return
	}
	idx, err := loadIndex(eng)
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
	eng, ok := s.eng(w, r)
	if !ok {
		return
	}
	file, start, end, err := history.ParseFileSpec(r.URL.Query().Get("spec"))
	if err != nil || file == "" {
		fail(w, errors.New("give a file, file:line or file:start-end"), http.StatusBadRequest)
		return
	}
	// Paths are relative to the project root here, never the server's cwd.
	rel, err := history.ProjectPath(eng.Store.Root, filepath.Join(eng.Store.Root, filepath.FromSlash(file)))
	if err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	if start == 0 {
		entries, err := eng.Repo.LogWith(shadow.LogOptions{Paths: []string{rel}})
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
	origins, err := history.Why(eng.Repo, rel, start, end)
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
// (/timeline, /memory/…, /s/…, /q/…, /why/…, and the older /t and /g/…), which the page routes in the browser.
func pages(files fs.FS) http.Handler {
	static := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/memory" || p == "/timeline" || strings.HasPrefix(p, "/memory/") || p == "/g" || p == "/t" || strings.HasPrefix(p, "/g/") || strings.HasPrefix(p, "/s/") || strings.HasPrefix(p, "/q/") || strings.HasPrefix(p, "/why/") {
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
