package brain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// Pack is what a new chat receives: everything remembered on one path.
type Pack struct {
	Space   string `json:"space"`
	Graph   string `json:"graph"`
	GraphID string `json:"graph_id"`
	Node    string `json:"node"` // the node the pack ends at
	Head    string `json:"head"`
	Path    []Node `json:"path"` // root first
	// Sides are the options not picked yet and the asides saved at the
	// pack's last node, when it is a point. They aren't on the path.
	Sides       []Node `json:"sides,omitempty"`
	Fingerprint string `json:"fingerprint"`
	Markdown    string `json:"markdown"`
}

// Context builds the pack for a node on the active path (the head when nid is
// empty). It reads only that node and its ancestors, so nothing from another
// branch or graph can be in it. A node off the active path is refused: make it
// active first, which is a deliberate choice.
func (s *Space) Context(gid, nid string) (Pack, error) {
	g, err := s.loadGraph(gid)
	if err != nil {
		return Pack{}, err
	}
	if nid == "" {
		nid = g.Head
	}
	p := Pack{Space: s.Info.Name, Graph: g.Name, GraphID: g.ID, Node: nid, Head: g.Head}
	if nid == "" {
		p.Fingerprint = Fingerprint(nil)
		p.Markdown = render(p)
		return p, nil
	}
	active, err := s.ActivePath(gid)
	if err != nil {
		return Pack{}, err
	}
	end := -1
	for i, n := range active {
		if n.ID == nid {
			end = i
		}
	}
	if end < 0 {
		if _, err := s.loadNode(gid, nid); err != nil {
			return Pack{}, err
		}
		return Pack{}, fmt.Errorf("node %s is %w of graph %q (head %s): make it active first (Continue here in alog web)", nid, ErrInactive, g.Name, g.Head)
	}
	return s.pack(g, nid, active[:end+1]), nil
}

// pack is the context of node nid, whose path (root first, ending at nid) is
// path: for a chat on a live branch, which isn't the active path.
func (s *Space) pack(g Graph, nid string, path []Node) Pack {
	p := Pack{Space: s.Info.Name, Graph: g.Name, GraphID: g.ID, Node: nid, Head: g.Head, Path: path}
	if len(path) > 0 && path[len(path)-1].Kind == Point {
		if nodes, err := s.Nodes(g.ID); err == nil {
			for _, n := range nodes {
				if n.Parent == nid && sideNode(n) {
					p.Sides = append(p.Sides, n)
				}
			}
		}
	}
	p.Fingerprint = Fingerprint(p.Path)
	p.Markdown = render(p)
	return p
}

// Fingerprint identifies the exact content of a path: the ids and remembered
// text of every node on it, in order. Editing any of them changes it.
func Fingerprint(path []Node) string {
	type part struct {
		ID        string   `json:"id"`
		Kind      Kind     `json:"kind"`
		Title     string   `json:"title"`
		Summary   string   `json:"summary"`
		Decision  *Choice  `json:"decision"`
		Questions []string `json:"questions"`
		Snapshot  string   `json:"snapshot"`
		// Point content. Left out when empty, so the fingerprints of paths
		// without points stay what they were.
		Decisions     []PointDecision `json:"decisions,omitempty"`
		OpenQuestions []Question      `json:"open_questions,omitempty"`
		Supersedes    string          `json:"supersedes,omitempty"`
		Option        bool            `json:"option,omitempty"`
	}
	parts := make([]part, len(path))
	for i, n := range path {
		parts[i] = part{n.ID, n.Kind, n.Title, n.Summary, n.Decision, n.Questions, n.Snapshot, n.Decisions, n.OpenQuestions, n.Supersedes, n.Option}
	}
	data, _ := json.Marshal(parts)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:16]
}

func render(p Pack) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Context from alog\n\n")
	fmt.Fprintf(&b, "Space: %s · Graph: %s · Fingerprint: %s\n\n", p.Space, p.Graph, p.Fingerprint)
	if len(p.Path) == 0 {
		b.WriteString("This graph is new: nothing is remembered yet. Start fresh, with no prior context.\n\n")
	} else {
		b.WriteString("This is everything remembered on this line of thinking, oldest first. ")
		b.WriteString("Treat it as the only prior context: nothing from other chats, branches or graphs applies.\n\n")
		b.WriteString("Later decisions override earlier ones they explicitly replace or change. ")
		b.WriteString("The earlier one is then history, kept to explain what changed, and is no longer current. ")
		b.WriteString("Earlier decisions that nothing later replaces still hold.\n\n")
		at := map[string]int{}        // node id → its number
		revisedBy := map[string]int{} // decision id → number of the decision revising it
		lastPoint := -1               // the latest point holds every current decision
		for i, n := range p.Path {
			at[n.ID] = i + 1
			if n.Revises != "" {
				revisedBy[n.Revises] = i + 1
			}
			if n.Kind == Point {
				lastPoint = i
			}
		}
		for i, n := range p.Path {
			fmt.Fprintf(&b, "## %d. %s\n", i+1, n.Title)
			fmt.Fprintf(&b, "_%s · %s_\n\n", n.Kind, n.ID)
			if j, ok := revisedBy[n.ID]; ok {
				fmt.Fprintf(&b, "**Replaced by #%d.** History, no longer current.\n\n", j)
			}
			if j, ok := at[n.Revises]; ok && n.Revises != "" {
				fmt.Fprintf(&b, "**Revises #%d** (%s).\n\n", j, p.Path[j-1].Title)
			}
			if n.Summary != "" {
				b.WriteString(n.Summary + "\n\n")
			}
			if d := n.Decision; d != nil {
				switch {
				case d.By == ByUser && d.ProposedBy == ByAgent:
					fmt.Fprintf(&b, "**Proposed by the assistant, accepted by the user:** %s\n", d.Choice)
				case d.By == ByUser:
					fmt.Fprintf(&b, "**Decided by the user:** %s\n", d.Choice)
				case d.By == ByAgent:
					fmt.Fprintf(&b, "**Proposed by the assistant, not yet confirmed by the user:** %s\n", d.Choice)
				default:
					fmt.Fprintf(&b, "**Decided:** %s\n", d.Choice)
				}
				if len(d.Rejected) > 0 {
					fmt.Fprintf(&b, "**Rejected:** %s\n", strings.Join(d.Rejected, " · "))
				}
				if d.Why != "" {
					fmt.Fprintf(&b, "**Why:** %s\n", d.Why)
				}
				b.WriteString("\n")
			}
			if n.Snapshot != "" {
				fmt.Fprintf(&b, "Code snapshot: %s\n\n", n.Snapshot)
			}
			if n.Kind == Point {
				if i == lastPoint {
					renderPoint(&b, n)
					if i == len(p.Path)-1 {
						renderSides(&b, n, p.Sides)
					}
				} else {
					fmt.Fprintf(&b, "Its decisions are carried into point #%d, the latest.\n\n", lastPoint+1)
				}
			}
			if len(n.Questions) > 0 {
				b.WriteString("Open questions:\n")
				for _, q := range n.Questions {
					fmt.Fprintf(&b, "- %s\n", q)
				}
				b.WriteString("\n")
			}
		}
	}
	return b.String()
}

// renderSides writes the options not picked yet and the asides saved at the
// current point cur.
func renderSides(b *strings.Builder, cur Node, sides []Node) {
	var options, asides []Node
	for _, n := range sides {
		if n.Kind == Aside {
			asides = append(asides, n)
		} else {
			options = append(options, n)
		}
	}
	if len(options) > 0 {
		b.WriteString("Options saved at the current point, not picked yet (when the user picks one, send a checkpoint with pick set to its id):\n")
		was := map[string]PointDecision{}
		for _, d := range cur.Decisions {
			was[d.ID] = d
		}
		for _, o := range options {
			fmt.Fprintf(b, "- `%s` **%s**", o.ID, o.Title)
			if o.Summary != "" {
				fmt.Fprintf(b, ": %s", o.Summary)
			}
			b.WriteString("\n")
			for _, d := range o.Decisions {
				if w, ok := was[d.ID]; !ok {
					fmt.Fprintf(b, "  - adds **%s:** %s\n", d.Topic, d.Choice)
				} else if w.Choice != d.Choice {
					fmt.Fprintf(b, "  - changes **%s:** %s → %s\n", d.Topic, w.Choice, d.Choice)
				}
			}
		}
		b.WriteString("\n")
	}
	if len(asides) > 0 {
		b.WriteString("Side topics saved here (not decisions, not part of this line):\n")
		for _, a := range asides {
			fmt.Fprintf(b, "- %s", a.Title)
			if a.Summary != "" {
				fmt.Fprintf(b, ": %s", a.Summary)
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
}

// renderPoint writes the latest point's complete decisions and open
// questions, with the ids a checkpoint names to change them.
func renderPoint(b *strings.Builder, n Node) {
	fmt.Fprintf(b, "**Current point:** %s. This point holds every current decision: send checkpoints against it, naming decisions and questions by id.\n\n", n.ID)
	if len(n.Decisions) == 0 {
		b.WriteString("Decisions: none yet.\n\n")
	} else {
		b.WriteString("Decisions:\n")
		for _, d := range n.Decisions {
			who := "decided by the user"
			if d.By == ByAgent {
				who = "proposed by the assistant, not yet confirmed by the user"
			}
			fmt.Fprintf(b, "- `%s` **%s:** %s (%s", d.ID, d.Topic, d.Choice, who)
			b.WriteString(")\n")
			if d.Why != "" {
				fmt.Fprintf(b, "  - Why: %s\n", d.Why)
			}
			if len(d.Rejected) > 0 {
				fmt.Fprintf(b, "  - Rejected: %s\n", strings.Join(d.Rejected, " · "))
			}
		}
		b.WriteString("\n")
	}
	if len(n.OpenQuestions) > 0 {
		b.WriteString("Open questions (not decisions):\n")
		for _, q := range n.OpenQuestions {
			fmt.Fprintf(b, "- `%s` %s\n", q.ID, q.Text)
		}
		b.WriteString("\n")
	}
}
