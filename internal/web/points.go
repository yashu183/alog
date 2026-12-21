package web

import (
	"slices"

	"alog/internal/brain"
)

// A decision point is shown with what changed since the point it was built
// from (its predecessor):
//
//   - a copy made by a change: the point it supersedes (the chat's point,
//     merged into it);
//   - otherwise its parent, when that is a point.
//
// Points are never edited, so all of this is worked out from the nodes.

// Relations of a point to its predecessor.
const (
	relFirst   = "first"   // no point before it
	relChild   = "child"   // adds to its parent point
	relReplace = "replace" // a copy of an earlier point, merging the current one
)

type pointRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// decisionView is one of the point's decisions, with its change.
type decisionView struct {
	brain.PointDecision
	// Change is "new", "changed", "accepted" (the user took up the agent's
	// proposal as it was) or "same", against the predecessor.
	Change string `json:"change"`
	// Was is the decision in the predecessor, when it changed.
	Was *brain.PointDecision `json:"was,omitempty"`
	// History lists the versions of this decision along the point's line,
	// oldest first, one per change. Only set when it changed at least once.
	History []decisionVersion `json:"history,omitempty"`
}

type decisionVersion struct {
	Point  pointRef `json:"point"`
	Topic  string   `json:"topic"`
	Choice string   `json:"choice"`
	Why    string   `json:"why,omitempty"`
}

type questionView struct {
	brain.Question
	Change string `json:"change"` // "new", "changed" or "same"
	Was    string `json:"was,omitempty"`
}

// pointView is what the details pane shows for a point.
type pointView struct {
	Relation string    `json:"relation"`
	Previous *pointRef `json:"previous,omitempty"`
	// For a copy: the point copied (its parent), and the points merged
	// into it, from the one it supersedes back to the copied point's child.
	CopyOf     *pointRef  `json:"copy_of,omitempty"`
	Merged     []pointRef `json:"merged"`
	ReplacedBy []pointRef `json:"replaced_by"`
	// Option is "open" for an option nobody picked, "picked" for one the
	// line went on from (a child, or a branch ends at it), empty otherwise.
	Option    string                `json:"option,omitempty"`
	Decisions []decisionView        `json:"decisions"`
	Removed   []brain.PointDecision `json:"removed"`
	Questions []questionView        `json:"questions"`
	Resolved  []brain.Question      `json:"resolved"`
}

// predecessor is the point n was built from, and how.
func predecessor(byID map[string]brain.Node, n brain.Node) (brain.Node, string, bool) {
	for _, x := range []struct{ id, rel string }{{n.Supersedes, relReplace}, {n.Parent, relChild}} {
		if x.id == "" {
			continue
		}
		if p, ok := byID[x.id]; ok && p.Kind == brain.Point {
			return p, x.rel, true
		}
	}
	return brain.Node{}, relFirst, false
}

// viewPoint describes the point n among a graph's nodes.
func viewPoint(nodes []brain.Node, n brain.Node) pointView {
	byID := map[string]brain.Node{}
	for _, x := range nodes {
		byID[x.ID] = x
	}
	v := pointView{Relation: relFirst, Merged: []pointRef{}, ReplacedBy: []pointRef{},
		Decisions: []decisionView{}, Removed: []brain.PointDecision{}, Questions: []questionView{}, Resolved: []brain.Question{}}
	for _, x := range nodes {
		if x.Kind != brain.Point {
			continue
		}
		if n.Option && x.Parent == n.ID {
			v.Option = "picked"
		}
		if slices.Contains(mergedBy(byID, x), n.ID) {
			v.ReplacedBy = append(v.ReplacedBy, pointRef{x.ID, x.Title})
		}
	}

	if n.Option && v.Option == "" {
		v.Option = "open"
	}
	prev, rel, ok := predecessor(byID, n)
	v.Relation = rel
	before := map[string]brain.PointDecision{}
	beforeQ := map[string]string{}
	if ok {
		v.Previous = &pointRef{prev.ID, prev.Title}
		for _, d := range prev.Decisions {
			before[d.ID] = d
		}
		for _, q := range prev.OpenQuestions {
			beforeQ[q.ID] = q.Text
		}
	}

	if rel == relReplace {
		if p, ok := byID[n.Parent]; ok {
			v.CopyOf = &pointRef{p.ID, p.Title}
		}
		for _, id := range mergedBy(byID, n) {
			v.Merged = append(v.Merged, pointRef{id, byID[id].Title})
		}
	}
	line := lineage(byID, n)
	for _, d := range n.Decisions {
		dv := decisionView{PointDecision: d, Change: "same", History: versions(line, d.ID)}
		if was, had := before[d.ID]; !had {
			dv.Change = "new"
		} else if !sameDecision(was, d) {
			dv.Change = changeKind(was, d)
			dv.Was = &was
		}
		v.Decisions = append(v.Decisions, dv)
	}
	for _, d := range prev.Decisions {
		if !hasDecision(n.Decisions, d.ID) {
			v.Removed = append(v.Removed, d)
		}
	}
	for _, q := range n.OpenQuestions {
		qv := questionView{Question: q, Change: "same"}
		if was, had := beforeQ[q.ID]; !had {
			qv.Change = "new"
		} else if was != q.Text {
			qv.Change, qv.Was = "changed", was
		}
		v.Questions = append(v.Questions, qv)
	}
	for _, q := range prev.OpenQuestions {
		if !slices.ContainsFunc(n.OpenQuestions, func(x brain.Question) bool { return x.ID == q.ID }) {
			v.Resolved = append(v.Resolved, q)
		}
	}

	return v
}

// mergedBy lists the points the copy x merged: the one it supersedes, then
// back up to (not including) the point copied, its parent. Nil for a point
// that isn't a copy.
func mergedBy(byID map[string]brain.Node, x brain.Node) []string {
	var out []string
	for id, seen := x.Supersedes, map[string]bool{}; id != "" && id != x.Parent && !seen[id]; id = byID[id].Parent {
		if _, ok := byID[id]; !ok {
			break
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// lineage is n and the points it was built from, newest first.
func lineage(byID map[string]brain.Node, n brain.Node) []brain.Node {
	out := []brain.Node{n}
	seen := map[string]bool{n.ID: true}
	for {
		p, _, ok := predecessor(byID, out[len(out)-1])
		if !ok || seen[p.ID] {
			return out
		}
		seen[p.ID] = true
		out = append(out, p)
	}
}

// versions is decision id's versions along line (newest first), oldest
// first and one per change. Nil when it never changed.
func versions(line []brain.Node, id string) []decisionVersion {
	var out []decisionVersion
	for i := len(line) - 1; i >= 0; i-- {
		d, ok := findDecision(line[i].Decisions, id)
		if !ok {
			// Not added yet (ids are never reused, so nothing before
			// this point counts).
			out = nil
			continue
		}
		if len(out) > 0 {
			last := out[len(out)-1]
			// A new reason, or the user accepting the agent's proposal,
			// isn't a new version: only a different choice or topic is.
			if last.Topic == d.Topic && last.Choice == d.Choice {
				continue
			}
		}
		out = append(out, decisionVersion{pointRef{line[i].ID, line[i].Title}, d.Topic, d.Choice, d.Why})
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

func findDecision(list []brain.PointDecision, id string) (brain.PointDecision, bool) {
	for _, d := range list {
		if d.ID == id {
			return d, true
		}
	}
	return brain.PointDecision{}, false
}

func hasDecision(list []brain.PointDecision, id string) bool {
	_, ok := findDecision(list, id)
	return ok
}

// changeKind names how a decision differs from the point before:
// "accepted" when the user took up the agent's proposal as it was (same
// topic and choice), which isn't a change of mind, and "changed" otherwise.
func changeKind(was, d brain.PointDecision) string {
	if was.By == brain.ByAgent && d.By != brain.ByAgent && was.Topic == d.Topic && was.Choice == d.Choice {
		return "accepted"
	}
	return "changed"
}

func sameDecision(a, b brain.PointDecision) bool {
	return a.Topic == b.Topic && a.Choice == b.Choice && a.Why == b.Why && a.By == b.By &&
		slices.Equal(a.Rejected, b.Rejected)
}
