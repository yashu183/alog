package brain

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"alog/internal/redact"
)

// Suggestions are decisions the local model read in a checkpoint, waiting for
// the user to confirm or dismiss them.
//
// They are kept apart from the nodes, in suggestions.json, so nothing
// unconfirmed is ever part of a context. Confirming one adds a decision node
// at the head, which is allowed only while the checkpoint it came from is on
// the active path: a suggestion read from an inactive branch must not carry
// that branch's content into the active one.

// Suggestion is one proposed decision.
type Suggestion struct {
	ID       string    `json:"id"`
	From     string    `json:"from"` // the checkpoint it was read from
	Choice   Choice    `json:"choice"`
	Evidence string    `json:"evidence,omitempty"` // the checkpoint's sentence that shows it
	Source   string    `json:"source,omitempty"`   // e.g. "model:qwen3:8b"
	Created  time.Time `json:"created"`
}

// ErrSourceInactive means a suggestion's checkpoint is off the active path.
var ErrSourceInactive = errors.New("the checkpoint this was read from is not on the active path")

func (s *Space) suggestionsPath(gid string) string {
	return filepath.Join(s.graphDir(gid), "suggestions.json")
}

func (s *Space) loadSuggestions(gid string) ([]Suggestion, error) {
	var out []Suggestion
	err := readJSON(s.suggestionsPath(gid), &out)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return out, err
}

func (s *Space) saveSuggestions(gid string, list []Suggestion) error {
	if len(list) == 0 {
		err := os.Remove(s.suggestionsPath(gid))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return writeJSON(s.suggestionsPath(gid), list)
}

// Suggestions returns a graph's pending suggestions, oldest first.
func (s *Space) Suggestions(gid string) ([]Suggestion, error) {
	if _, err := s.loadGraph(gid); err != nil {
		return nil, err
	}
	return s.loadSuggestions(gid)
}

// Suggest replaces the pending suggestions read from checkpoint from with
// list. Text is redacted and empty choices are dropped. It returns what was stored.
func (s *Space) Suggest(gid, from string, list []Suggestion) ([]Suggestion, error) {
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	if _, err := s.loadNode(gid, from); err != nil {
		return nil, err
	}
	all, err := s.loadSuggestions(gid)
	if err != nil {
		return nil, err
	}
	kept := all[:0]
	for _, x := range all {
		if x.From != from {
			kept = append(kept, x)
		}
	}
	taken := map[string]bool{}
	for _, x := range kept {
		taken[x.ID] = true
	}
	known, err := s.pathDecisions(gid, from)
	if err != nil {
		return nil, err
	}
	var added []Suggestion
	for _, x := range list {
		x.Choice = cleanChoice(x.Choice)
		if x.Choice.Choice == "" || Repeats(x.Choice.Choice, known) != nil {
			continue
		}
		x.ID = newID("s", func(id string) bool { return taken[id] })
		taken[x.ID] = true
		x.From = from
		x.Evidence = redact.String(oneLine(x.Evidence))
		x.Source = oneLine(x.Source)
		x.Created = now()
		added = append(added, x)
	}
	return added, s.saveSuggestions(gid, append(kept, added...))
}

// ConfirmSuggestion records a suggestion as the user's decision: a decision
// node at the head. change, when not nil, edits the decision first. The
// suggestion's checkpoint must be on the active path.
func (s *Space) ConfirmSuggestion(gid, sid string, change *Choice) (Node, error) {
	unlock, err := s.lock()
	if err != nil {
		return Node{}, err
	}
	defer unlock()
	all, err := s.loadSuggestions(gid)
	if err != nil {
		return Node{}, err
	}
	i := indexOf(all, sid)
	if i < 0 {
		return Node{}, fmt.Errorf("suggestion %s: %w", sid, ErrNotFound)
	}
	g, f, err := s.writable(gid)
	if err != nil {
		return Node{}, err
	}
	if ok, err := s.onPath(gid, g.Head, all[i].From); err != nil {
		return Node{}, err
	} else if !ok {
		return Node{}, fmt.Errorf("%w: make it active first, or dismiss the suggestion", ErrSourceInactive)
	}
	c := all[i].Choice
	if change != nil {
		c = *change
	}
	n := Node{Kind: Decision, Parent: g.Head, Decision: &c, Source: "suggested"}
	if all[i].Source != "" {
		n.Source = "suggested by " + all[i].Source
	}
	if err := clean(&n); err != nil {
		return Node{}, err
	}
	n, err = s.addLocked(gid, g, f, n, &pendingChats{})
	if err != nil {
		return Node{}, err
	}
	if err := s.advanceChats(gid, f, g.Head, n.ID); err != nil {
		return Node{}, err
	}
	return n, s.saveSuggestions(gid, append(all[:i], all[i+1:]...))
}

// advanceChats moves the chats at node from (the old head) to node to, which
// was just added under it. A decision confirmed from a chat's checkpoint
// extends that chat: without this, the chat would be behind and stop saving.
// On a graph with branch records only the selected branch's chats move: a
// chat explored from the same node is on another branch. Call with the lock
// held.
func (s *Space) advanceChats(gid string, f *branchFile, from, to string) error {
	if from == "" {
		return nil
	}
	chats, err := s.loadChats(gid)
	if err != nil {
		return err
	}
	sel := ""
	if f != nil && f.recorded() {
		if b := f.selected(); b != nil {
			sel = b.ID
		}
	}
	moved := false
	for k, c := range chats {
		if c.Tip != from {
			continue
		}
		if f != nil {
			if id, bound := f.Bindings[k]; contains(f.Retired, k) || (bound && id != sel) {
				continue
			}
		}
		c.Tip = to
		chats[k] = c
		moved = true
	}
	if !moved {
		return nil
	}
	return s.saveChats(gid, chats)
}

// DismissSuggestion deletes a suggestion.
func (s *Space) DismissSuggestion(gid, sid string) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	all, err := s.loadSuggestions(gid)
	if err != nil {
		return err
	}
	i := indexOf(all, sid)
	if i < 0 {
		return fmt.Errorf("suggestion %s: %w", sid, ErrNotFound)
	}
	return s.saveSuggestions(gid, append(all[:i], all[i+1:]...))
}

// dropSuggestions removes the suggestions read from deleted nodes. Call with
// the lock held.
func (s *Space) dropSuggestions(gid string, gone []Node) error {
	all, err := s.loadSuggestions(gid)
	if err != nil || len(all) == 0 {
		return err
	}
	deleted := map[string]bool{}
	for _, n := range gone {
		deleted[n.ID] = true
	}
	kept := all[:0]
	for _, x := range all {
		if !deleted[x.From] {
			kept = append(kept, x)
		}
	}
	if len(kept) == len(all) {
		return nil
	}
	return s.saveSuggestions(gid, kept)
}

// pathDecisions returns the current decisions a suggestion from the
// checkpoint from could repeat: those on its own path and, when it is on the
// active path, those up to the head (where a confirmed one would go).
func (s *Space) pathDecisions(gid, from string) ([]Node, error) {
	path, err := s.Path(gid, from)
	if err != nil {
		return nil, err
	}
	g, err := s.loadGraph(gid)
	if err != nil {
		return nil, err
	}
	if ok, err := s.onPath(gid, g.Head, from); err != nil {
		return nil, err
	} else if ok {
		if path, err = s.Path(gid, g.Head); err != nil {
			return nil, err
		}
	}
	return CurrentDecisions(path), nil
}

// DecidedSinceCheckpoint reports whether a decision was recorded between the
// checkpoint nid and the checkpoint before it on its path.
func (s *Space) DecidedSinceCheckpoint(gid, nid string) bool {
	path, err := s.Path(gid, nid)
	if err != nil {
		return false
	}
	for i := len(path) - 2; i >= 0; i-- {
		switch path[i].Kind {
		case Decision:
			return true
		case Idea:
			return false
		}
	}
	return false
}

// CurrentDecisions returns the decisions on path that no later decision on
// it revises.
func CurrentDecisions(path []Node) []Node {
	revised := map[string]bool{}
	for _, n := range path {
		if n.Revises != "" {
			revised[n.Revises] = true
		}
	}
	var out []Node
	for _, n := range path {
		if n.Kind == Decision && n.Decision != nil && !revised[n.ID] {
			out = append(out, n)
		}
	}
	return out
}

// Repeats returns the decision in known that choice says again, or nil. A
// choice repeats a decision when at least two thirds of its words are in the
// decision's title and choice, and so is every number and negation in it ($59
// instead of $49, or "no trial" against "a trial", is a new decision). It errs
// towards keeping: a repeat let through costs a click, a decision taken for a
// repeat is lost. Rejected options aren't compared, so bringing one back is new.
func Repeats(choice string, known []Node) *Node {
	w := words(choice)
	if len(w) < 2 {
		return nil
	}
	for i := range known {
		if sameWords(w, words(known[i].Title+" "+known[i].Decision.Choice)) {
			return &known[i]
		}
	}
	return nil
}

func sameWords(w, k map[string]bool) bool {
	hits := 0
	for word := range w {
		if k[word] {
			hits++
		} else if negations[word] || (word[0] >= '0' && word[0] <= '9') {
			return false
		}
	}
	return 3*hits >= 2*len(w)
}

var negations = map[string]bool{"no": true, "not": true, "never": true, "without": true, "don": true, "dont": true}

var stopWords = map[string]bool{"a": true, "an": true, "and": true, "the": true, "of": true, "to": true, "in": true,
	"on": true, "for": true, "with": true, "from": true, "at": true, "by": true, "or": true, "is": true, "be": true,
	"we": true, "it": true, "as": true}

// words splits text into lowercase words without stop words, plurals folded
// ("seats" is "seat").
func words(text string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if stopWords[w] {
			continue
		}
		if len(w) > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") {
			w = w[:len(w)-1]
		}
		out[w] = true
	}
	return out
}

// onPath reports whether nid is tip or one of its ancestors.
func (s *Space) onPath(gid, tip, nid string) (bool, error) {
	if tip == "" {
		return false, nil
	}
	path, err := s.Path(gid, tip)
	if err != nil {
		return false, err
	}
	for _, n := range path {
		if n.ID == nid {
			return true, nil
		}
	}
	return false, nil
}

func indexOf(list []Suggestion, id string) int {
	for i, x := range list {
		if x.ID == id {
			return i
		}
	}
	return -1
}

func cleanChoice(c Choice) Choice {
	c.Choice = redact.String(oneLine(c.Choice))
	c.Why = redact.String(oneLine(c.Why))
	c.Evidence = redact.String(oneLine(c.Evidence))
	if c.By != ByUser && c.By != ByAgent {
		c.By = ""
	}
	var rej []string
	for _, r := range c.Rejected {
		if r = redact.String(oneLine(r)); r != "" {
			rej = append(rej, r)
		}
	}
	c.Rejected = rej
	return c
}

// Preview is what a chat continuing from nid would remember, for any node,
// active or not. Only the graph view uses it, to show the user what a node
// holds before they continue from it: chats get Context, which refuses
// inactive nodes.
func (s *Space) Preview(gid, nid string) (Pack, error) {
	g, err := s.loadGraph(gid)
	if err != nil {
		return Pack{}, err
	}
	path, err := s.Path(gid, nid)
	if err != nil {
		return Pack{}, err
	}
	p := Pack{Space: s.Info.Name, Graph: g.Name, GraphID: g.ID, Node: nid, Head: g.Head, Path: path}
	p.Fingerprint = Fingerprint(path)
	p.Markdown = render(p)
	return p, nil
}
