package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// names are the Timeline's own names for projects and sessions, given in
// the web view. They live in alog's home (names.json), never in a project:
// the folder and its turns keep their real names, only the label changes.
type names struct {
	Projects map[string]string            `json:"projects,omitempty"` // root → name
	Sessions map[string]map[string]string `json:"sessions,omitempty"` // root → session → name
}

var namesMu sync.Mutex

const maxName = 120

func (s *Server) namesFile() string { return filepath.Join(s.Home, "names.json") }

// loadNames reads names.json. A missing or unreadable file is no names.
func (s *Server) loadNames() names {
	var n names
	if s.Home == "" {
		return n
	}
	if data, err := os.ReadFile(s.namesFile()); err == nil {
		_ = json.Unmarshal(data, &n)
	}
	return n
}

func (s *Server) saveNames(n names) error {
	data, err := json.MarshalIndent(n, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.namesFile() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.namesFile())
}

// apiRename names a project or one of its sessions. An empty name goes
// back to the default (the folder's name, or the session's first prompt).
func (s *Server) apiRename(w http.ResponseWriter, r *http.Request) {
	var a struct{ Root, Session, Name string }
	if err := readBody(r, &a); err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	if s.Home == "" {
		fail(w, errors.New("alog has no home folder to keep names in"), http.StatusInternalServerError)
		return
	}
	a.Name = strings.Join(strings.Fields(a.Name), " ")
	if len(a.Name) > maxName {
		fail(w, errors.New("that name is too long"), http.StatusBadRequest)
		return
	}
	known := false
	for _, e := range s.projects() {
		known = known || e.Store.Root == a.Root
	}
	if !known {
		fail(w, errors.New("no alog timeline for that project"), http.StatusNotFound)
		return
	}
	if len(a.Session) > 200 {
		fail(w, errors.New("bad session"), http.StatusBadRequest)
		return
	}
	namesMu.Lock()
	defer namesMu.Unlock()
	n := s.loadNames()
	if a.Session == "" {
		if n.Projects == nil {
			n.Projects = map[string]string{}
		}
		set(n.Projects, a.Root, a.Name)
	} else {
		if n.Sessions == nil {
			n.Sessions = map[string]map[string]string{}
		}
		if n.Sessions[a.Root] == nil {
			n.Sessions[a.Root] = map[string]string{}
		}
		set(n.Sessions[a.Root], a.Session, a.Name)
		if len(n.Sessions[a.Root]) == 0 {
			delete(n.Sessions, a.Root)
		}
	}
	if err := s.saveNames(n); err != nil {
		fail(w, err, http.StatusInternalServerError)
		return
	}
	reply(w, map[string]any{"name": a.Name})
}

func set(m map[string]string, k, v string) {
	if v == "" {
		delete(m, k)
	} else {
		m[k] = v
	}
}
