package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"alog/internal/brain"
	"alog/internal/capture"
	"alog/internal/engine"
)

// The memory graph API. Reads show the user everything in a graph, inactive
// branches included: the user owns it. Isolation is for chats, and chats only
// ever get context through a chat key (MCP) or a seed built from the active
// path, never through this API.

// repoRef names the project's own space in URLs. Ideation spaces use their
// directory name (a slug), which can never be "repo"'s path.
const repoRef = "repo"

func (s *Server) graphRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/spaces", s.apiSpaces)
	mux.HandleFunc("GET /api/graph/{space}/{graph}", s.apiGraph)
	mux.HandleFunc("GET /api/node/{space}/{graph}/{node}", s.apiNode)

	mux.HandleFunc("POST /api/space", s.apiNewSpace)
	mux.HandleFunc("POST /api/graph/{space}", s.apiNewGraph)
	mux.HandleFunc("POST /api/space/{space}/forget", s.apiForgetSpace)
	mux.HandleFunc("POST /api/graph/{space}/{graph}/add", s.apiAdd)
	mux.HandleFunc("POST /api/graph/{space}/{graph}/open", s.apiOpenHead)
	mux.HandleFunc("POST /api/graph/{space}/{graph}/forget", s.apiForgetGraph)
	mux.HandleFunc("POST /api/graph/{space}/{graph}/rename", s.apiRenameGraph)
	mux.HandleFunc("POST /api/node/{space}/{graph}/{node}/activate", s.apiActivate)
	mux.HandleFunc("POST /api/node/{space}/{graph}/{node}/continue", s.apiContinue)
	mux.HandleFunc("POST /api/node/{space}/{graph}/{node}/explore", s.apiExplore)
	mux.HandleFunc("POST /api/node/{space}/{graph}/{node}/edit", s.apiEdit)
	mux.HandleFunc("POST /api/node/{space}/{graph}/{node}/forget", s.apiForget)
}

// spaceInfo is a space as the page lists it.
type spaceInfo struct {
	Ref    string      `json:"ref"`
	Name   string      `json:"name"`
	Kind   string      `json:"kind"`
	Graphs []graphInfo `json:"graphs"`
	// Folder is the Claude Code folder the space belongs to, if any.
	Folder string `json:"folder,omitempty"`
	// Surfaces are where the space's graphs were made: "desktop-chat",
	// "code-tab" or "terminal" (see surfacesOf).
	Surfaces []string `json:"surfaces"`
}

type graphInfo struct {
	brain.Graph
	Nodes    int       `json:"nodes"`
	Updated  time.Time `json:"updated"` // the newest node, or the graph's creation
	Surfaces []string  `json:"surfaces"`
	// HeadTitle names the head node, for the Memory home's cards.
	HeadTitle string `json:"head_title,omitempty"`
}

// Where a graph was made, for the Memory browser's three folders.
const (
	surfaceChat = "desktop-chat"
	surfaceTab  = brain.SurfaceCodeTab
	surfaceTerm = brain.SurfaceTerminal
)

// nodeSurface is where a node was made. Nodes from Claude Code saved before
// alog recorded the surface count as the terminal. Nodes alog wrote itself
// (the web view, the CLI, the local model) say nothing.
func nodeSurface(n brain.Node) string {
	switch {
	case n.Surface != "":
		return n.Surface
	case strings.HasPrefix(n.Source, "claude-code"):
		return surfaceTerm
	case n.Source == "" || n.Source == "web" || n.Source == "cli" || strings.HasPrefix(n.Source, "model:"):
		return ""
	}
	return surfaceChat
}

// surfacesOf lists the surfaces of a graph's nodes, in the browser's order.
// A graph with none is a Claude Code folder's (or this repo's) when its
// space is one, and a chat's otherwise.
func surfacesOf(nodes []brain.Node, code bool) []string {
	seen := map[string]bool{}
	for _, n := range nodes {
		if s := nodeSurface(n); s != "" {
			seen[s] = true
		}
	}
	if len(seen) == 0 {
		if code {
			return []string{surfaceTerm}
		}
		return []string{surfaceChat}
	}
	out := []string{}
	for _, s := range []string{surfaceChat, surfaceTab, surfaceTerm} {
		if seen[s] {
			out = append(out, s)
		}
	}
	return out
}

// space opens the space a URL names. create makes the project's space on
// first use (ideation spaces are created with POST /api/space).
func (s *Server) space(ref string, create bool) (*brain.Space, error) {
	if ref == repoRef {
		if s.Eng == nil {
			return nil, fmt.Errorf("no project is open: %w", brain.ErrNotFound)
		}
		if create {
			return brain.OpenRepoSpace(s.Eng.Store.Root)
		}
		return brain.OpenSpace(brain.RepoDir(s.Eng.Store.Root))
	}
	// A slug has no separators or dots, so it can't name a path outside spaces/.
	if ref == "" || brain.Slug(ref) != ref || s.Home == "" {
		return nil, fmt.Errorf("space %q: %w", ref, brain.ErrNotFound)
	}
	return brain.OpenSpace(filepath.Join(brain.SpacesDir(s.Home), ref))
}

// engine is the project engine when the URL names the project's space: code
// nodes live in its shadow repo.
func (s *Server) engine(r *http.Request) *engine.Engine {
	if r.PathValue("space") == repoRef {
		return s.Eng
	}
	return nil
}

func (s *Server) graph(r *http.Request) (*brain.Space, brain.Graph, error) {
	sp, err := s.space(r.PathValue("space"), false)
	if err != nil {
		return nil, brain.Graph{}, err
	}
	g, err := sp.Graph(r.PathValue("graph"))
	return sp, g, err
}

func (s *Server) node(r *http.Request) (*brain.Space, brain.Graph, brain.Node, error) {
	sp, g, err := s.graph(r)
	if err != nil {
		return nil, g, brain.Node{}, err
	}
	n, err := sp.Node(g.ID, r.PathValue("node"))
	return sp, g, n, err
}

func describe(ref string, sp *brain.Space, folder string) spaceInfo {
	info := spaceInfo{Ref: ref, Name: sp.Info.Name, Kind: sp.Info.Kind, Graphs: []graphInfo{}, Folder: folder}
	code := folder != "" || sp.Info.Kind == "repo"
	seen := map[string]bool{}
	gs, _ := sp.Graphs()
	for _, g := range gs {
		nodes, _ := sp.Nodes(g.ID)
		gi := graphInfo{Graph: g, Nodes: len(nodes), Updated: g.Created, Surfaces: surfacesOf(nodes, code)}
		for _, n := range nodes {
			if n.Created.After(gi.Updated) {
				gi.Updated = n.Created
			}
			if n.ID == g.Head {
				gi.HeadTitle = n.Title
			}
		}
		for _, s := range gi.Surfaces {
			seen[s] = true
		}
		info.Graphs = append(info.Graphs, gi)
	}
	if len(seen) == 0 {
		info.Surfaces = surfacesOf(nil, code)
	} else {
		for _, s := range []string{surfaceChat, surfaceTab, surfaceTerm} {
			if seen[s] {
				info.Surfaces = append(info.Surfaces, s)
			}
		}
	}
	return info
}

func (s *Server) apiSpaces(w http.ResponseWriter, r *http.Request) {
	out := []spaceInfo{}
	if s.Eng != nil {
		if sp, err := s.space(repoRef, false); err == nil {
			// Its folder lets the page show it with that folder's
			// decision space, as one folder.
			out = append(out, describe(repoRef, sp, s.Eng.Store.Root))
		}
	}
	if s.Home != "" {
		spaces, err := brain.ListSpaces(s.Home)
		if err != nil {
			fail(w, err, http.StatusInternalServerError)
			return
		}
		folders := capture.FolderSpaces(s.Home)
		for _, sp := range spaces {
			out = append(out, describe(filepath.Base(sp.Dir), sp, folders[sp.Dir]))
		}
	}
	reply(w, map[string]any{"spaces": out, "project": s.Eng != nil})
}

func (s *Server) apiGraph(w http.ResponseWriter, r *http.Request) {
	sp, g, err := s.graph(r)
	if err != nil {
		failErr(w, err)
		return
	}
	nodes, err := sp.Nodes(g.ID)
	if err != nil {
		failErr(w, err)
		return
	}
	path, err := sp.ActivePath(g.ID)
	if err != nil {
		failErr(w, err)
		return
	}
	active := []string{}
	onPath := map[string]brain.Node{}
	for _, n := range path {
		active = append(active, n.ID)
		onPath[n.ID] = n
	}
	// The selected path's confirmations show on its nodes.
	for i, n := range nodes {
		if p, ok := onPath[n.ID]; ok {
			nodes[i] = p
		}
	}
	branches, err := sp.Branches(g.ID)
	if err != nil {
		failErr(w, err)
		return
	}
	g, _ = sp.Graph(g.ID) // Branches may have finished an interrupted change
	if nodes == nil {
		nodes = []brain.Node{}
	}
	reply(w, map[string]any{
		"space":    map[string]string{"ref": r.PathValue("space"), "name": sp.Info.Name, "kind": sp.Info.Kind},
		"graph":    g,
		"nodes":    nodes,
		"active":   active,
		"branches": branches,
		"lines":    lineStatus(nodes, branches.Branches),
	})
}

// lineStatus gives each node the status of the best branch through it:
// selected, live, parked, then abandoned.
func lineStatus(nodes []brain.Node, branches []brain.Branch) map[string]string {
	parent := map[string]string{}
	for _, n := range nodes {
		parent[n.ID] = n.Parent
	}
	order := map[string]int{brain.Selected: 0, brain.Live: 1, brain.Parked: 2, brain.Abandoned: 3}
	out := map[string]string{}
	for _, b := range branches {
		for id, seen := b.Tip, map[string]bool{}; id != "" && !seen[id]; id = parent[id] {
			seen[id] = true
			if cur, ok := out[id]; !ok || order[b.Status] < order[cur] {
				out[id] = b.Status
			}
		}
	}
	return out
}

// apiNode is one node with what it remembers: the context a chat continuing
// from it would get, and, for Forget, everything under it.
func (s *Server) apiNode(w http.ResponseWriter, r *http.Request) {
	sp, g, n, err := s.node(r)
	if err != nil {
		failErr(w, err)
		return
	}
	pack, err := sp.Preview(g.ID, n.ID)
	if err != nil {
		failErr(w, err)
		return
	}
	active, err := sp.IsActive(g.ID, n.ID)
	if err != nil {
		failErr(w, err)
		return
	}
	if active {
		// Show it as the selected path holds it, with its confirmations.
		if path, err := sp.ActivePath(g.ID); err == nil {
			for _, p := range path {
				if p.ID == n.ID {
					n = p
				}
			}
		}
	}
	sub, err := sp.Subtree(g.ID, n.ID)
	if err != nil {
		failErr(w, err)
		return
	}
	status := "inactive"
	if n.ID == g.Head {
		status = "head"
	} else if active {
		status = "active"
	}
	out := map[string]any{"node": n, "status": status, "remembers": pack, "subtree": sub}
	if n.Kind == brain.Point {
		nodes, err := sp.Nodes(g.ID)
		if err != nil {
			failErr(w, err)
			return
		}
		v := viewPoint(nodes, n)
		if v.Option == "open" {
			if info, err := sp.Branches(g.ID); err == nil {
				for _, b := range info.Branches {
					if b.Tip == n.ID {
						v.Option = "picked"
					}
				}
			}
		}
		out["point"] = v
	}
	if eng := s.engine(r); eng != nil && n.Kind == brain.Code && n.Snapshot != "" {
		out["restore"] = restorePlan(eng, n.Snapshot)
	}
	reply(w, out)
}

// restorePlan is what putting the files back to a snapshot would change.
func restorePlan(eng *engine.Engine, snapshot string) map[string]any {
	plan := map[string]any{"files": []string{}, "unsaved": false, "agents": 0}
	head, err := eng.Repo.Head()
	if err != nil {
		return plan
	}
	if changes, err := eng.Repo.Diff(head, snapshot); err == nil {
		files := []string{}
		for _, c := range changes {
			files = append(files, c[0]+" "+c[1])
		}
		plan["files"] = files
	}
	plan["unsaved"], _ = eng.Repo.Dirty()
	if open, err := eng.OpenTurns(); err == nil {
		plan["agents"] = len(open)
	}
	return plan
}

// ---------------------------------------------------------------------------
// writes

// readBody decodes a POST's JSON body into v. An empty body is fine.
func readBody(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("bad request body: %w", err)
	}
	return nil
}

func (s *Server) apiNewSpace(w http.ResponseWriter, r *http.Request) {
	var a struct{ Name string }
	if err := readBody(r, &a); err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	if s.Home == "" {
		fail(w, errors.New("no alog home directory"), http.StatusInternalServerError)
		return
	}
	sp, err := brain.NewSpace(s.Home, a.Name)
	if err != nil {
		failErr(w, err)
		return
	}
	reply(w, describe(filepath.Base(sp.Dir), sp, ""))
}

func (s *Server) apiNewGraph(w http.ResponseWriter, r *http.Request) {
	var a struct{ Name string }
	if err := readBody(r, &a); err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	sp, err := s.space(r.PathValue("space"), true)
	if err != nil {
		failErr(w, err)
		return
	}
	g, err := sp.NewGraph(a.Name, "")
	if err != nil {
		failErr(w, err)
		return
	}
	reply(w, map[string]any{"graph": g})
}

// choiceBody is a decision as the page sends it.
type choiceBody struct {
	Choice   string   `json:"choice"`
	Rejected []string `json:"rejected"`
	Why      string   `json:"why"`
}

func (c *choiceBody) choice() *brain.Choice {
	if c == nil {
		return nil
	}
	return &brain.Choice{Choice: c.Choice, Rejected: c.Rejected, Why: c.Why}
}

// apiAdd records something the user decided or pinned, at the head.
func (s *Server) apiAdd(w http.ResponseWriter, r *http.Request) {
	var a struct {
		Kind     string      `json:"kind"`
		Title    string      `json:"title"`
		Summary  string      `json:"summary"`
		Decision *choiceBody `json:"decision"`
		Parent   string      `json:"parent"` // the head the page saw
	}
	if err := readBody(r, &a); err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	sp, g, err := s.graph(r)
	if err != nil {
		failErr(w, err)
		return
	}
	kind := brain.Kind(a.Kind)
	if kind != brain.Decision && kind != brain.Note {
		fail(w, errors.New("from the graph view you can add a decision or a note"), http.StatusBadRequest)
		return
	}
	// A chat's next checkpoint builds on the point it stands at: a node
	// added after a point would hide that point from it.
	if a.Parent != "" {
		if p, err := sp.Node(g.ID, a.Parent); err == nil && p.Kind == brain.Point {
			fail(w, errors.New("this graph holds decision points: they're saved by a checkpoint in a chat, so nothing else can be added after one"), http.StatusConflict)
			return
		}
	}
	n := brain.Node{Kind: kind, Parent: a.Parent, Title: a.Title, Summary: a.Summary, Source: "web"}
	if kind == brain.Decision {
		n.Decision = a.Decision.choice()
	}
	// Add checks a.Parent is still the head, so a page that's out of date
	// can't put a node somewhere the user didn't see.
	n, err = sp.Add(g.ID, n)
	if err != nil {
		failErr(w, err)
		return
	}
	reply(w, map[string]any{"node": n})
}

// chat starts a new chat at tip: a Claude Desktop chat with its own key, or,
// from a code node, a Claude Code session in the project (alog's hooks bind
// it to the head). The page shows the link for the user to click, and the
// seed to copy.
func (s *Server) chat(w http.ResponseWriter, eng *engine.Engine, sp *brain.Space, g brain.Graph, tip, prevHead string) {
	pack, err := sp.Context(g.ID, tip)
	if err != nil {
		failErr(w, err)
		return
	}
	var seed, link, app string
	if n, err := sp.Node(g.ID, tip); err == nil && n.Kind == brain.Code && eng != nil {
		seed = brain.CodeSeed(pack)
		link, app = brain.NewCodeURL(seed, eng.Store.Root), "code"
	} else {
		key, err := sp.IssueKey(g.ID, tip, "web")
		if err != nil {
			failErr(w, err)
			return
		}
		seed = brain.Seed(pack, key)
		link, app = brain.NewChatURL(seed), "desktop"
	}
	reply(w, map[string]any{
		"app":        app,
		"link":       link,
		"seed":       seed,
		"remembered": len(pack.Path),
		"short_seed": !strings.HasPrefix(seed, pack.Markdown), // too long for a link: Claude loads it with the key
		"prev_head":  prevHead,
		"head":       tip,
	})
}

func (s *Server) apiOpenHead(w http.ResponseWriter, r *http.Request) {
	sp, g, err := s.graph(r)
	if err != nil {
		failErr(w, err)
		return
	}
	s.chat(w, s.engine(r), sp, g, g.Head, g.Head)
}

// moveHead makes a node the head. A code node also puts the project's files
// back to its snapshot, which the page must confirm with "restore": true.
func (s *Server) moveHead(w http.ResponseWriter, r *http.Request) (*brain.Space, brain.Graph, brain.Node, string, bool) {
	var a struct {
		Restore bool `json:"restore"`
	}
	if err := readBody(r, &a); err != nil {
		fail(w, err, http.StatusBadRequest)
		return nil, brain.Graph{}, brain.Node{}, "", false
	}
	sp, g, n, err := s.node(r)
	if err != nil {
		failErr(w, err)
		return nil, g, n, "", false
	}
	if n.Kind != brain.Code || n.ID == g.Head { // the head's files are already the ones on disk
		prev, err := sp.Activate(g.ID, n.ID)
		if err != nil {
			failErr(w, err)
			return nil, g, n, "", false
		}
		return sp, g, n, prev, true
	}
	eng := s.engine(r)
	if eng == nil {
		fail(w, errors.New("code snapshots can only be restored with alog web started in their project"), http.StatusBadRequest)
		return nil, g, n, "", false
	}
	if !a.Restore {
		fail(w, errors.New("this puts the project's files back to that snapshot: confirm it first"), http.StatusConflict)
		return nil, g, n, "", false
	}
	if _, err := eng.ActivateNode(sp, g.ID, n.ID); err != nil {
		failErr(w, err)
		return nil, g, n, "", false
	}
	return sp, g, n, g.Head, true
}

// apiContinue is "Continue here": the node becomes the head (later nodes turn
// inactive) and a new chat starts from it, with only its path as context.
func (s *Server) apiContinue(w http.ResponseWriter, r *http.Request) {
	sp, g, n, prev, ok := s.moveHead(w, r)
	if !ok {
		return
	}
	s.chat(w, s.engine(r), sp, g, n.ID, prev)
}

// apiExplore is "Explore from here": a new live branch at the node and a
// chat bound to it (a Claude Code session for a graph captured from Claude
// Code, else a Claude Desktop chat). The head, the selected branch and every
// other chat stay as they are.
func (s *Server) apiExplore(w http.ResponseWriter, r *http.Request) {
	var a struct {
		Name string `json:"name"`
	}
	if err := readBody(r, &a); err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	sp, g, n, err := s.node(r)
	if err != nil {
		failErr(w, err)
		return
	}
	x, err := sp.Explore(g.ID, n.ID, a.Name, "web")
	if err != nil {
		failErr(w, err)
		return
	}
	seed, link, app := capture.ExploreChat(s.Home, sp, g.ID, x)
	reply(w, map[string]any{
		"app":        app,
		"link":       link,
		"seed":       seed,
		"remembered": len(x.Pack.Path),
		"short_seed": !strings.HasPrefix(seed, x.Pack.Markdown),
		"prev_head":  g.Head,
		"head":       g.Head,
		"branch":     x.Branch,
	})
}

// apiActivate is "Make active": the node becomes the head, without a new chat.
func (s *Server) apiActivate(w http.ResponseWriter, r *http.Request) {
	_, _, n, prev, ok := s.moveHead(w, r)
	if !ok {
		return
	}
	reply(w, map[string]any{"head": n.ID, "prev_head": prev})
}

func (s *Server) apiEdit(w http.ResponseWriter, r *http.Request) {
	var a struct {
		Title     string      `json:"title"`
		Summary   string      `json:"summary"`
		Questions []string    `json:"questions"`
		Decision  *choiceBody `json:"decision"`
	}
	if err := readBody(r, &a); err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	sp, g, n, err := s.node(r)
	if err != nil {
		failErr(w, err)
		return
	}
	n, err = sp.Edit(g.ID, n.ID, func(n *brain.Node) {
		n.Title, n.Summary, n.Questions = a.Title, a.Summary, a.Questions
		if n.Kind == brain.Decision && a.Decision != nil {
			n.Decision = a.Decision.choice()
		}
	})
	if err != nil {
		failErr(w, err)
		return
	}
	reply(w, map[string]any{"node": n})
}

// apiForget deletes a node and everything under it. The page sends the ids it
// listed to the user, and the forget goes ahead only if that is still exactly
// what would be deleted.
func (s *Server) apiForget(w http.ResponseWriter, r *http.Request) {
	var a struct {
		IDs []string `json:"ids"`
	}
	if err := readBody(r, &a); err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	sp, g, n, err := s.node(r)
	if err != nil {
		failErr(w, err)
		return
	}
	sub, err := sp.Subtree(g.ID, n.ID)
	if err != nil {
		failErr(w, err)
		return
	}
	want := make([]string, len(sub))
	for i, x := range sub {
		want[i] = x.ID
	}
	got := slices.Clone(a.IDs)
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(want, got) {
		fail(w, errors.New("the graph changed since you looked: review what will be forgotten again"), http.StatusConflict)
		return
	}
	res := engine.ForgetResult{}
	if eng := s.engine(r); eng != nil {
		res, err = eng.ForgetNodes(sp, g.ID, n.ID)
	} else {
		res.Nodes, err = sp.Forget(g.ID, n.ID)
	}
	if err != nil {
		failErr(w, err)
		return
	}
	g, _ = sp.Graph(g.ID)
	reply(w, map[string]any{"forgotten": len(res.Nodes), "snapshots": res.Commits, "head": g.Head})
}

// apiForgetGraph deletes a whole graph. The page sends the graph's name, typed
// by the user.
// apiForgetSpace deletes a space with everything in it: its graphs, nodes and
// chat keys. The user types the space's name to confirm. This
// repo's space is only deleted once it has no graphs: each graph's code
// snapshots are forgotten through the shadow repo, one graph at a time.
func (s *Server) apiForgetSpace(w http.ResponseWriter, r *http.Request) {
	var a struct{ Name string }
	if err := readBody(r, &a); err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	ref := r.PathValue("space")
	sp, err := s.space(ref, false)
	if err != nil {
		failErr(w, err)
		return
	}
	if a.Name != sp.Info.Name {
		fail(w, fmt.Errorf("type the space's name, %q, to delete it", sp.Info.Name), http.StatusBadRequest)
		return
	}
	if ref == repoRef {
		if gs, _ := sp.Graphs(); len(gs) > 0 {
			fail(w, fmt.Errorf("this repo's space still has %d %s: delete them first, so their code snapshots are forgotten too", len(gs), plural(len(gs), "graph", "graphs")), http.StatusConflict)
			return
		}
	}
	if err := sp.Remove(); err != nil {
		failErr(w, err)
		return
	}
	reply(w, map[string]any{"forgotten": ref})
}

func (s *Server) apiForgetGraph(w http.ResponseWriter, r *http.Request) {
	var a struct{ Name string }
	if err := readBody(r, &a); err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	sp, g, err := s.graph(r)
	if err != nil {
		failErr(w, err)
		return
	}
	if a.Name != g.Name {
		fail(w, fmt.Errorf("type the graph's name, %q, to forget it", g.Name), http.StatusBadRequest)
		return
	}
	if eng := s.engine(r); eng != nil {
		_, err = eng.ForgetGraph(sp, g.ID)
	} else {
		err = sp.ForgetGraph(g.ID)
	}
	if err != nil {
		failErr(w, err)
		return
	}
	reply(w, map[string]any{"forgotten": g.ID})
}

// apiRenameGraph changes a graph's name. Chat keys and links use its id, so
// they keep working.
func (s *Server) apiRenameGraph(w http.ResponseWriter, r *http.Request) {
	var a struct{ Name string }
	if err := readBody(r, &a); err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	sp, g, err := s.graph(r)
	if err != nil {
		failErr(w, err)
		return
	}
	ng, err := sp.Rename(g.ID, a.Name)
	if err != nil {
		failErr(w, err)
		return
	}
	reply(w, map[string]any{"graph": ng})
}

// failErr picks the status for a brain error.
func failErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, brain.ErrNotFound):
		fail(w, err, http.StatusNotFound)
	case errors.Is(err, brain.ErrStale), errors.Is(err, brain.ErrExists),
		errors.Is(err, engine.ErrAgentWorking), errors.Is(err, engine.ErrOnDisk), errors.Is(err, brain.ErrHasCode):
		fail(w, err, http.StatusConflict)
	default:
		fail(w, err, http.StatusBadRequest)
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
