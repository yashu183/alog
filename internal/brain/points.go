package brain

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"alog/internal/redact"
)

// Decision points (manual mode).
//
// A point is the complete state of the decisions at one checkpoint the user
// asked for: every current decision and open question, so one point read on
// its own says where things stand. Claude proposes only what changed (a
// PointDelta); alog owns everything else: it merges the delta into the chat's
// current point, decides where the new point goes, and writes it.
//
//   - Nothing changed: no point is written.
//   - Only additions (decisions or questions), or questions modified or
//     resolved: a child of the current point.
//   - A decision modified or removed, with or without additions: a copy of the
//     point where that decision was first set (the earliest, when several
//     change), as its child, with the change and with everything saved since
//     merged in. It supersedes the current point, which stays, untouched, with
//     the points between them, as history. A decision first set in the
//     current point needs no copy: the new point is its child.
//
// Points are never edited: a change is always a new point.
//
// Alternatives. A change is a change, whatever it touches: alog never starts a
// branch by itself. Only when the user asks to keep something as an
// alternative (IntentAlternative) does alog start a new live branch at the
// current point, save the new point there as its child, and move the chat
// onto it, in one write. The current branch, its tip, the selected branch and
// the head stay as they were.
//
// Beside the line, also only on the user's request:
//
//   - An aside (IntentAside) is a side topic: something the user wanted to
//     learn or talk about that isn't a decision here (a title and a
//     summary). It hangs beside the chat's point; nothing moves.
//   - Options are suggestions Claude laid out (two or more). Each is saved
//     as a complete point, an option, beside the chat's point; nothing
//     moves. When the user picks one (Pick), the chat and its branch move
//     onto it, and the others stay beside as options not taken.
//
// Neither an aside nor an option nobody picked is a branch.

// PointSchema is the layout version written into each point.
const PointSchema = 1

// PointDecision is one decision held by a point. Its id is stable: a later
// point that changes it keeps the id.
type PointDecision struct {
	ID       string   `json:"id"`
	Topic    string   `json:"topic"`
	Choice   string   `json:"choice"`
	Why      string   `json:"why,omitempty"`
	Rejected []string `json:"rejected,omitempty"`
	By       string   `json:"by,omitempty"` // ByUser or ByAgent
}

// Question is an open question held by a point. It isn't a decision.
type Question struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// PointDelta is what Claude proposes for a checkpoint: only what changed
// since the chat's current point. Anything it doesn't mention is kept.
type PointDelta struct {
	// Base is the point the delta was written against: the chat's current
	// point, as its context showed it. Empty for a chat with no point yet.
	Base    string
	Title   string
	Summary string
	Source  string
	Surface string

	Add    []PointDecision  // new decisions (no id: alog gives one)
	Modify []DecisionChange // changes to current decisions, by id
	Remove []string         // ids of decisions to drop: the only way one goes

	AddQuestions     []string
	ModifyQuestions  []Question // new text, by id
	ResolveQuestions []string   // ids of questions answered or dropped

	// Intent is what the user asked for: IntentContinue (the default),
	// or IntentAlternative.
	Intent string
	// BranchName names the new branch, when one is started (optional).
	BranchName string

	// Options are the options Claude laid out, each a change of the
	// current point: two or more, sent alone.
	Options []PointOption
	// Pick is the option (a point id) the user chose, among those saved
	// at the current point. Changes sent with it apply after it.
	Pick string
}

// PointOption is one option Claude laid out: what it would change. Decisions
// it adds or changes are Claude's proposal unless By says otherwise.
type PointOption struct {
	Title, Summary   string
	Add              []PointDecision
	Modify           []DecisionChange
	Remove           []string
	AddQuestions     []string
	ResolveQuestions []string
}

// MaxOptions is how many options one checkpoint can lay out.
const MaxOptions = 6

// Intents of a checkpoint.
const (
	IntentContinue    = "continue"    // the default: alog decides where it goes, never a branch
	IntentAlternative = "alternative" // "keep this as an alternative": a new branch
	IntentAside       = "aside"       // a side topic, not a decision: beside the point
)

// DecisionChange changes one decision. Empty fields keep what it had;
// Rejected is changed only when set.
type DecisionChange struct {
	ID       string
	Topic    string
	Choice   string
	Why      string
	By       string
	Rejected *[]string
}

// Placement is where SavePoint put the new point.
type Placement string

const (
	PlaceUnchanged Placement = "unchanged" // nothing new: no point written
	PlaceFirst     Placement = "first"     // the chat's first point
	PlaceChild     Placement = "child"     // only additions: under the current point
	PlaceReplace   Placement = "replace"   // decisions changed: beside it, superseding it
	PlaceBranch    Placement = "branch"    // an alternative: on a new branch
	PlaceAside     Placement = "aside"     // a side topic beside the current point
	PlaceOptions   Placement = "options"   // options beside the current point
	PlacePicked    Placement = "picked"    // an option picked, nothing else changed
)

// PointChanges says what a delta did to the current point.
type PointChanges struct {
	Added, Modified, Removed           []string // decision ids
	QuestionsAdded, QuestionsChanged   []string // question ids
	QuestionsResolved                  []string
	Before                             []PointDecision // the current point's decisions
	After                              []PointDecision // the new point's decisions
	decisionsChanged, questionsChanged bool
}

// Empty reports whether the delta changed nothing.
func (c PointChanges) Empty() bool { return !c.decisionsChanged && !c.questionsChanged }

// Replaces reports whether a current decision was changed or removed.
func (c PointChanges) Replaces() bool { return len(c.Modified) > 0 || len(c.Removed) > 0 }

// PointResult is the outcome of SavePoint.
type PointResult struct {
	Placement Placement
	Node      Node   // the new point, or the current one when nothing changed
	Branch    string // the branch it was written on, when the graph has records
	Changes   PointChanges
	// For PlaceBranch: the branch the chat left (unchanged) and the new
	// branch's name.
	From       string
	BranchName string
	// Options are the options saved (PlaceOptions). Picked is the option
	// the chat moved onto, when the checkpoint picked one.
	Options []Node
	Picked  *Node
}

// Errors of SavePoint.
var (
	// ErrInvalidDelta wraps every reason a delta is refused.
	ErrInvalidDelta = errors.New("invalid checkpoint")
	// ErrPointOnly means a point was added some other way than SavePoint.
	ErrPointOnly = errors.New("decision points are only written by a checkpoint")
	// ErrPointImmutable means an edit of a point was refused.
	ErrPointImmutable = errors.New("decision points are never edited: save a new checkpoint instead")
)

// PointStaleError means the chat's current point isn't the delta's base: the
// chat saved since its context was read (or another save won a race).
type PointStaleError struct{ Base, Current string }

func (e *PointStaleError) Error() string {
	return fmt.Sprintf("this checkpoint was written against point %s, but the chat's current point is %s: read the context again and send the changes against it",
		orNone(e.Base), orNone(e.Current))
}

func (e *PointStaleError) Is(target error) bool { return target == ErrStale }

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidDelta, fmt.Sprintf(format, a...))
}

// SavePoint saves a checkpoint for the chat holding key: it merges delta into
// the chat's current point and writes the complete new point where it
// belongs, on the chat's own branch. Only that branch's tip moves, and the
// head only when that branch is selected.
func (s *Space) SavePoint(gid, key string, delta PointDelta) (PointResult, error) {
	unlock, err := s.lock()
	if err != nil {
		return PointResult{}, err
	}
	defer unlock()
	chats, err := s.loadChats(gid)
	if err != nil {
		return PointResult{}, err
	}
	c, ok := chats[key]
	if !ok {
		return PointResult{}, ErrNoKey
	}
	g, f, err := s.writable(gid)
	if err != nil {
		return PointResult{}, err
	}
	if contains(f.Retired, key) {
		return PointResult{}, ErrRetired
	}
	// A graph with nodes gets its branches recorded, so the point goes on
	// the chat's branch by id. An empty graph has no branch yet: its first
	// point is the head's first node.
	if !f.recorded() && g.Head != "" {
		if c.Tip != g.Head {
			// Another session saved first on the graph's only line.
			if err := s.catchUp(gid, chats, key, c, g.Head, "", c.Tip == "" || s.onLine(gid, g.Head, c.Tip)); err != nil {
				return PointResult{}, err
			}
			return PointResult{}, s.behind(gid, f, c.Tip)
		}
		if err := s.materialize(gid, g, f); err != nil {
			return PointResult{}, err
		}
	}
	branch := -1
	if f.recorded() {
		f.settle(key, &c)
		i, err := f.chatBranch(key, c.Tip)
		if err != nil {
			return PointResult{}, err
		}
		if i < 0 {
			// A chat that started on the empty graph, while the graph has
			// a single line: that line is its own.
			if c.Tip == "" && len(f.Branches) == 1 && f.Branches[0].Status == Selected {
				if err := s.catchUp(gid, chats, key, c, f.Branches[0].Tip, f.Branches[0].Name, true); err != nil {
					return PointResult{}, err
				}
			}
			return PointResult{}, s.behind(gid, f, c.Tip)
		}
		b := f.Branches[i]
		if b.Status == Parked || b.Status == Abandoned {
			return PointResult{}, &ClosedError{Branch: b.Name, Status: b.Status}
		}
		if c.Tip != b.Tip {
			// The binding says this is the chat's own branch: another
			// session moved it on. Only a bound chat catches up, and only on
			// its own branch.
			_, bound := f.Bindings[key]
			if err := s.catchUp(gid, chats, key, c, b.Tip, b.Name, bound); err != nil {
				return PointResult{}, err
			}
			return PointResult{}, ErrBehind
		}
		branch = i
	} else if c.Tip != "" {
		return PointResult{}, ErrBehind
	}

	tip := c.Tip
	// cur is the point whose decisions carry on: the tip, or, when plain
	// checkpoints (ideas, as older alog builds and auto mode save) follow
	// it, the nearest point above them. The new point still goes after the
	// tip.
	var cur *Node
	if tip != "" {
		if _, err := s.loadNode(gid, tip); err != nil {
			return PointResult{}, err
		}
		path, err := s.Path(gid, tip)
		if err != nil {
			return PointResult{}, err
		}
		for i := len(path) - 1; i >= 0; i-- {
			if path[i].Kind == Point {
				cur = &path[i]
				break
			}
		}
	}

	current := ""
	if cur != nil {
		current = cur.ID
	}
	intent := strings.ToLower(strings.TrimSpace(delta.Intent))
	switch intent {
	case "", IntentContinue, IntentAlternative, IntentAside:
	case "replace": // older clients: a change replaces anyway
	default:
		return PointResult{}, invalid("intent %q: want continue, alternative or aside", delta.Intent)
	}
	if intent == IntentAside {
		return s.saveAside(gid, tip, delta)
	}
	if len(delta.Options) > 0 {
		return s.saveOptions(gid, cur, delta, intent)
	}
	var picked *Node
	if pick := strings.TrimSpace(delta.Pick); pick != "" {
		if cur == nil || strings.TrimSpace(delta.Base) != cur.ID {
			return PointResult{}, &PointStaleError{Base: delta.Base, Current: current}
		}
		o, err := s.loadNode(gid, pick)
		if err != nil || o.Kind != Point || !o.Option || o.Parent != cur.ID {
			return PointResult{}, invalid("pick %s: not an option saved at the current point %s (see the options in the context)", pick, cur.ID)
		}
		if branch < 0 {
			return PointResult{}, invalid("pick %s: this chat has no branch to move", pick)
		}
		// The chat and its branch move onto the option, in one write.
		f.bind(key, f.Branches[branch].ID)
		if err := s.advance(gid, g, f, branch, o.ID, &pendingChats{Key: key}, tip); err != nil {
			return PointResult{}, err
		}
		c.Tip = o.ID
		chats[key] = c
		if err := s.saveChats(gid, chats); err != nil {
			return PointResult{}, err
		}
		if g, f, err = s.writable(gid); err != nil {
			return PointResult{}, err
		}
		cur, tip, current, picked = &o, o.ID, o.ID, &o
		delta.Base = o.ID
	}
	merged, changes, err := mergePoint(cur, delta)
	if err != nil {
		return PointResult{}, err
	}
	base := strings.TrimSpace(delta.Base)
	if base != current && base != tip {
		// A retry of a save that already happened changes nothing against
		// the new point: say so instead of refusing it.
		if changes.Empty() && cur != nil {
			return PointResult{Placement: PlaceUnchanged, Node: *cur, Changes: changes}, nil
		}
		return PointResult{}, &PointStaleError{Base: base, Current: current}
	}
	if changes.Empty() && picked != nil {
		return PointResult{Placement: PlacePicked, Node: *picked, Picked: picked, Branch: f.Branches[branch].ID}, nil
	}
	if changes.Empty() {
		if cur == nil {
			return PointResult{}, invalid("there is nothing to checkpoint yet: no decisions or open questions")
		}
		return PointResult{Placement: PlaceUnchanged, Node: *cur, Changes: changes}, nil
	}
	newBranch := intent == IntentAlternative
	if newBranch && cur == nil {
		return PointResult{}, invalid("there is no current direction yet to keep this apart from: save it as the first checkpoint")
	}

	n := merged
	n.Kind, n.Schema = Point, PointSchema
	n.Source, n.Surface = delta.Source, delta.Surface
	n.Title = delta.Title
	n.Summary = delta.Summary
	placement := PlaceFirst
	switch {
	case cur == nil:
		n.Parent = tip
	case newBranch:
		placement = PlaceBranch
		n.Parent = cur.ID // the alternative forks at the current point
	case changes.Replaces():
		// A copy of the point where the earliest changed decision was first
		// set, with the change, and with everything saved since merged in
		// (the new point is complete). The points merged in stay as history.
		// A decision first set in the current point needs no copy: the new
		// point simply follows it.
		origin, err := s.decisionOrigin(gid, *cur, append(slices.Clone(changes.Modified), changes.Removed...))
		if err != nil {
			return PointResult{}, err
		}
		if origin == cur.ID {
			placement = PlaceChild
			n.Parent = tip // after any plain checkpoints that follow the point
		} else {
			placement = PlaceReplace
			n.Parent, n.Supersedes = origin, cur.ID
		}
	default:
		placement = PlaceChild
		n.Parent = tip // after any plain checkpoints that follow the point
	}
	if err := clean(&n); err != nil {
		return PointResult{}, invalid("%v", err)
	}
	var path []Node
	if tip != "" {
		if path, err = s.Path(gid, tip); err != nil {
			return PointResult{}, err
		}
	}
	n.Fingerprint = Fingerprint(path)

	// The marker first: an older binary must refuse the space before it
	// could ever read a point as an idea and rewrite it.
	if err := s.markFormat(formatPoints); err != nil {
		return PointResult{}, err
	}
	res := PointResult{Placement: placement, Changes: changes, Picked: picked}
	switch {
	case newBranch:
		// A new live branch from the current point takes the point,
		// and the chat moves onto it. Branch, binding and tip are written
		// together in branches.json, so an interrupted save never leaves
		// the chat bound to a branch without its point, and the branch it
		// left is never touched.
		nodes, err := s.Nodes(gid)
		if err != nil {
			return PointResult{}, err
		}
		nb := altBranch(derive(nodes, g.Head, f.Branches), n.Parent, delta.BranchName, changes)
		res.From, res.Branch, res.BranchName = f.Branches[branch].ID, nb.ID, nb.Name
		f.Branches = append(f.Branches, nb)
		f.bind(key, nb.ID)
		n, err = s.moveTo(gid, g, f, len(f.Branches)-1, n, &pendingChats{Key: key, From: tip}, n.Parent)
		if err != nil {
			return PointResult{}, err
		}
	case branch >= 0:
		f.bind(key, f.Branches[branch].ID)
		res.Branch = f.Branches[branch].ID
		n, err = s.moveTo(gid, g, f, branch, n, &pendingChats{Key: key}, tip)
	default:
		n, err = s.addLocked(gid, g, f, n, &pendingChats{Key: key})
	}
	if err != nil {
		return PointResult{}, err
	}
	res.Node = n
	c.Tip = n.ID
	chats[key] = c
	if err := s.saveChats(gid, chats); err != nil {
		return PointResult{}, err
	}
	return res, crash("chats")
}

// saveAside saves a side topic beside the chat's tip. Nothing moves. Call
// with the lock held.
func (s *Space) saveAside(gid, tip string, d PointDelta) (PointResult, error) {
	if len(d.Add)+len(d.Modify)+len(d.Remove)+len(d.AddQuestions)+len(d.ModifyQuestions)+len(d.ResolveQuestions)+len(d.Options) > 0 || d.Pick != "" {
		return PointResult{}, invalid("an aside holds no decisions or questions: send it alone, with a title and a summary, and save decisions in a checkpoint of their own")
	}
	n := Node{Kind: Aside, Parent: tip, Title: d.Title, Summary: d.Summary, Source: d.Source, Surface: d.Surface}
	if strings.TrimSpace(n.Summary) == "" {
		return PointResult{}, invalid("an aside needs a summary of what was talked about")
	}
	if err := clean(&n); err != nil {
		return PointResult{}, invalid("%v", err)
	}
	if err := s.markFormat(formatPoints); err != nil {
		return PointResult{}, err
	}
	n, err := s.writeNew(gid, n)
	if err != nil {
		return PointResult{}, err
	}
	return PointResult{Placement: PlaceAside, Node: n}, crash("node")
}

// saveOptions saves the options laid out at the current point cur, each a
// complete point beside it. Nothing moves. Every option is checked before
// any is written. Call with the lock held.
func (s *Space) saveOptions(gid string, cur *Node, d PointDelta, intent string) (PointResult, error) {
	if cur == nil {
		return PointResult{}, invalid("options need a current point to start from: save the first checkpoint first")
	}
	if strings.TrimSpace(d.Base) != cur.ID {
		return PointResult{}, &PointStaleError{Base: d.Base, Current: cur.ID}
	}
	if len(d.Add)+len(d.Modify)+len(d.Remove)+len(d.AddQuestions)+len(d.ModifyQuestions)+len(d.ResolveQuestions) > 0 || d.Pick != "" || intent == IntentAlternative {
		return PointResult{}, invalid("send options alone: each option carries its own changes")
	}
	if len(d.Options) < 2 || len(d.Options) > MaxOptions {
		return PointResult{}, invalid("%d options: send between 2 and %d", len(d.Options), MaxOptions)
	}
	path, err := s.Path(gid, cur.ID)
	if err != nil {
		return PointResult{}, err
	}
	var out []Node
	for i, o := range d.Options {
		od := PointDelta{Add: slices.Clone(o.Add), Modify: slices.Clone(o.Modify), Remove: o.Remove, AddQuestions: o.AddQuestions, ResolveQuestions: o.ResolveQuestions}
		for j := range od.Add {
			if od.Add[j].By == "" {
				od.Add[j].By = ByAgent
			}
		}
		for j := range od.Modify {
			if od.Modify[j].By == "" {
				od.Modify[j].By = ByAgent
			}
		}
		n, ch, err := mergePoint(cur, od)
		if err != nil {
			return PointResult{}, fmt.Errorf("option %d: %w", i+1, err)
		}
		if ch.Empty() {
			return PointResult{}, invalid("option %d %q changes nothing", i+1, o.Title)
		}
		n.Kind, n.Schema, n.Option = Point, PointSchema, true
		n.Parent, n.Title, n.Summary, n.Source, n.Surface = cur.ID, o.Title, o.Summary, d.Source, d.Surface
		if err := clean(&n); err != nil {
			return PointResult{}, invalid("option %d: %v", i+1, err)
		}
		n.Fingerprint = Fingerprint(path)
		out = append(out, n)
	}
	if err := s.markFormat(formatPoints); err != nil {
		return PointResult{}, err
	}
	for i := range out {
		if out[i], err = s.writeNew(gid, out[i]); err != nil {
			return PointResult{}, err
		}
	}
	return PointResult{Placement: PlaceOptions, Node: *cur, Options: out}, crash("node")
}

// decisionOrigin is the point where the earliest of ids was first set on
// cur's line: going back from cur, the last point that still holds it. Points
// hold every current decision, so a decision runs unbroken from where it was
// set to cur.
func (s *Space) decisionOrigin(gid string, cur Node, ids []string) (string, error) {
	path, err := s.pathRaw(gid, cur.ID)
	if err != nil {
		return "", err
	}
	origin := len(path) - 1
	for _, id := range ids {
		i := len(path) - 1
		for i > 0 && path[i-1].Kind == Point && hasDecision(path[i-1].Decisions, id) {
			i--
		}
		origin = min(origin, i)
	}
	return path[origin].ID, nil
}

// mergePoint applies delta to the current point cur (nil for none) and
// returns the new point's content (decisions and questions) and what
// changed. It refuses the whole delta for any unknown or repeated id, and
// never drops a decision or question that isn't named for removal.
func mergePoint(cur *Node, d PointDelta) (Node, PointChanges, error) {
	var ch PointChanges
	var decisions []PointDecision
	var questions []Question
	if cur != nil {
		for _, x := range cur.Decisions {
			x.Rejected = slices.Clone(x.Rejected)
			decisions = append(decisions, x)
		}
		questions = slices.Clone(cur.OpenQuestions)
		ch.Before = slices.Clone(cur.Decisions)
	}
	byID := func(id string) int {
		for i := range decisions {
			if decisions[i].ID == id {
				return i
			}
		}
		return -1
	}
	byTopic := func(topic string, except string) int {
		for i := range decisions {
			if decisions[i].ID != except && strings.EqualFold(decisions[i].Topic, topic) {
				return i
			}
		}
		return -1
	}
	qByID := func(id string) int {
		for i := range questions {
			if questions[i].ID == id {
				return i
			}
		}
		return -1
	}

	// Every id must be one of the current point's, named once.
	var unknown []string
	seen := map[string]bool{}
	for _, id := range append(changeIDs(d.Modify), d.Remove...) {
		id = strings.TrimSpace(id)
		if byID(id) < 0 {
			unknown = append(unknown, orNone(id))
		} else if seen[id] {
			return Node{}, ch, invalid("decision %s is named more than once", id)
		}
		seen[id] = true
	}
	qseen := map[string]bool{}
	for _, id := range append(questionIDs(d.ModifyQuestions), d.ResolveQuestions...) {
		id = strings.TrimSpace(id)
		if qByID(id) < 0 {
			unknown = append(unknown, orNone(id))
		} else if qseen[id] {
			return Node{}, ch, invalid("question %s is named more than once", id)
		}
		qseen[id] = true
	}
	if len(unknown) > 0 {
		return Node{}, ch, invalid("unknown id %s: only ids in the chat's current point can be changed, and new decisions or questions get their id from alog", strings.Join(unknown, ", "))
	}

	for _, m := range d.Modify {
		i := byID(strings.TrimSpace(m.ID))
		was := decisions[i]
		x := was
		if v := line(m.Topic); v != "" {
			x.Topic = v
		}
		if v := line(m.Choice); v != "" {
			x.Choice = v
		}
		if v := text(m.Why); v != "" {
			x.Why = v
		}
		if m.By != "" {
			x.By = m.By
		}
		if m.Rejected != nil {
			x.Rejected = lines(*m.Rejected)
		}
		if x.By != ByUser && x.By != ByAgent {
			return Node{}, ch, invalid("decision %s: by must be %q or %q", x.ID, ByUser, ByAgent)
		}
		if j := byTopic(x.Topic, x.ID); j >= 0 {
			return Node{}, ch, invalid("decision %s: topic %q is already decision %s", x.ID, x.Topic, decisions[j].ID)
		}
		if !sameDecision(was, x) {
			decisions[i] = x
			ch.Modified = append(ch.Modified, x.ID)
		}
	}
	for _, id := range d.Remove {
		i := byID(strings.TrimSpace(id))
		ch.Removed = append(ch.Removed, decisions[i].ID)
		decisions = slices.Delete(decisions, i, i+1)
	}
	taken := func(id string) bool { return byID(id) >= 0 || (cur != nil && hasDecision(cur.Decisions, id)) }
	for _, a := range d.Add {
		if strings.TrimSpace(a.ID) != "" {
			return Node{}, ch, invalid("new decision %q came with id %s: new decisions get their id from alog (to change one, use modify)", a.Topic, a.ID)
		}
		a.Topic, a.Choice, a.Why, a.Rejected = line(a.Topic), line(a.Choice), text(a.Why), lines(a.Rejected)
		if a.By == "" {
			a.By = ByUser
		}
		if a.Topic == "" || a.Choice == "" {
			return Node{}, ch, invalid("a new decision needs a topic and a choice")
		}
		if a.By != ByUser && a.By != ByAgent {
			return Node{}, ch, invalid("decision %q: by must be %q or %q", a.Topic, ByUser, ByAgent)
		}
		if j := byTopic(a.Topic, ""); j >= 0 {
			if strings.EqualFold(decisions[j].Choice, a.Choice) {
				continue // already decided just so: a repeat adds nothing
			}
			return Node{}, ch, invalid("topic %q is already decision %s (%q): modify it instead of adding it again", a.Topic, decisions[j].ID, decisions[j].Choice)
		}
		a.ID = newID("d", taken)
		decisions = append(decisions, a)
		ch.Added = append(ch.Added, a.ID)
	}

	for _, m := range d.ModifyQuestions {
		i := qByID(strings.TrimSpace(m.ID))
		v := line(m.Text)
		if v == "" {
			return Node{}, ch, invalid("question %s: empty text (resolve it instead)", m.ID)
		}
		if v != questions[i].Text {
			questions[i].Text = v
			ch.QuestionsChanged = append(ch.QuestionsChanged, questions[i].ID)
		}
	}
	for _, id := range d.ResolveQuestions {
		i := qByID(strings.TrimSpace(id))
		ch.QuestionsResolved = append(ch.QuestionsResolved, questions[i].ID)
		questions = slices.Delete(questions, i, i+1)
	}
	qTaken := func(id string) bool { return qByID(id) >= 0 || (cur != nil && hasQuestion(cur.OpenQuestions, id)) }
	for _, q := range d.AddQuestions {
		v := line(q)
		if v == "" {
			continue
		}
		dup := false
		for _, x := range questions {
			dup = dup || strings.EqualFold(x.Text, v)
		}
		if dup {
			continue
		}
		id := newID("q", qTaken)
		questions = append(questions, Question{ID: id, Text: v})
		ch.QuestionsAdded = append(ch.QuestionsAdded, id)
	}

	ch.decisionsChanged = len(ch.Added)+len(ch.Modified)+len(ch.Removed) > 0
	ch.questionsChanged = len(ch.QuestionsAdded)+len(ch.QuestionsChanged)+len(ch.QuestionsResolved) > 0
	ch.After = decisions
	return Node{Decisions: decisions, OpenQuestions: questions}, ch, nil
}

func changeIDs(list []DecisionChange) []string {
	out := make([]string, len(list))
	for i, m := range list {
		out[i] = m.ID
	}
	return out
}

func questionIDs(list []Question) []string {
	out := make([]string, len(list))
	for i, q := range list {
		out[i] = q.ID
	}
	return out
}

func hasDecision(list []PointDecision, id string) bool {
	for _, x := range list {
		if x.ID == id {
			return true
		}
	}
	return false
}

func hasQuestion(list []Question, id string) bool {
	for _, x := range list {
		if x.ID == id {
			return true
		}
	}
	return false
}

func sameDecision(a, b PointDecision) bool {
	return a.Topic == b.Topic && a.Choice == b.Choice && a.Why == b.Why && a.By == b.By &&
		slices.Equal(a.Rejected, b.Rejected)
}

// line is s on one line, with secrets hidden.
func line(s string) string { return oneLine(redact.String(s)) }

// text is s trimmed, with secrets hidden.
func text(s string) string { return strings.TrimSpace(redact.String(s)) }

func lines(list []string) []string {
	var out []string
	for _, x := range list {
		if x = line(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// altBranch is the new live branch for an alternative, starting at fork. Its
// name is the one asked for, else the first decision that changed or was
// added.
func altBranch(all []Branch, fork, name string, ch PointChanges) Branch {
	names := map[string]bool{}
	for _, b := range all {
		names[strings.ToLower(b.Name)] = true
	}
	name = oneLine(name)
	if name == "" {
		after := map[string]PointDecision{}
		for _, d := range ch.After {
			after[d.ID] = d
		}
		for _, id := range append(slices.Clone(ch.Modified), ch.Added...) {
			if d, ok := after[id]; ok && name == "" {
				name = d.Topic + ": " + d.Choice
			}
		}
		if name == "" {
			name = "alternative direction"
		}
		name = shortTitle(name)
	}
	via := IntentAlternative
	at := now()
	return Branch{ID: newBranchID(all), Name: uniqueName(names, name), Tip: fork, Fork: fork, Status: Live, Created: at,
		History: []BranchEvent{{Status: Live, Via: via, At: at}}}
}

// CatchUpError means the chat was behind the latest point of its own line:
// another session saved there first. Nothing was saved. The chat now stands
// at Latest, so the change must be read again against it and sent anew.
type CatchUpError struct {
	From   string // where the chat was
	Latest Node   // the point it now stands at
	Branch string // the branch's name ("" before branch records)
}

func (e *CatchUpError) Error() string {
	return fmt.Sprintf("another session saved first: this chat moved from %s to the latest point %s %q; nothing was saved", orNone(e.From), e.Latest.ID, e.Latest.Title)
}

// catchUp moves the chat to its line's latest point, when ok and that point
// is a point, and reports it as a CatchUpError. It writes only the chat's
// tip: no node, no branch, no binding. It returns nil when the chat can't
// catch up there. Call with the lock held.
func (s *Space) catchUp(gid string, chats map[string]Chat, key string, c Chat, latest, branch string, ok bool) error {
	if !ok || latest == "" {
		return nil
	}
	n, err := s.loadNode(gid, latest)
	if err != nil || n.Kind != Point {
		return nil
	}
	from := c.Tip
	c.Tip = latest
	chats[key] = c
	if err := s.saveChats(gid, chats); err != nil {
		return err
	}
	return &CatchUpError{From: from, Latest: n, Branch: branch}
}

// onLine reports whether node nid is on the path to tip.
func (s *Space) onLine(gid, tip, nid string) bool {
	path, err := s.pathRaw(gid, tip)
	if err != nil {
		return false
	}
	for _, n := range path {
		if n.ID == nid {
			return true
		}
	}
	return false
}
