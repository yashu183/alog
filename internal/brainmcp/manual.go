package brainmcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"alog/internal/brain"
	"alog/internal/capture"
	"alog/internal/config"
	"alog/internal/mcp"
)

// Manual mode. Nothing is saved until the user asks for a checkpoint. Then
// Claude sends only what changed since the chat's current point, and alog
// owns the rest: the complete snapshot, where the point goes, graph
// branches and persistence. decide isn't offered: decisions live inside
// points.

// manualTemplate is the instructions in manual mode. %s is how to offer a
// checkpoint and where the key comes from, which differ between chat apps
// and Claude Code.
const manualTemplate = `alog is the user's memory graph, kept on their machine, organised as spaces, graphs (one per idea, feature or project) and points. alog is in manual mode: nothing is saved unless the user asks.

%s- Save only when the user explicitly asks for a checkpoint ("checkpoint", "save this", or choosing to save when you offered). Never save on your own, and never because the conversation changed.
- A checkpoint is the user's decisions at this moment. alog keeps the complete list in the chat's current point (shown in its context, with ids). Send only what changed since that point:
  - add: decisions newly made (topic, choice, why, rejected options, by "user" or "agent" for a proposal the user hasn't confirmed). No id: alog gives one.
  - modify: a current decision that changed, by its id, with only the fields that changed.
  - remove: ids of decisions the user dropped. A decision you don't mention is kept, so never resend unchanged decisions and never remove one just because it wasn't discussed.
  - add_questions, modify_questions, resolve_questions: open questions, by id. A question is never a decision.
  - base: the id of the current point you're changing (empty for the first checkpoint).
- intent: leave it out unless the user explicitly asks to keep this as an alternative ("keep this as an alternative", "save it as another option"): then send "alternative". Never infer it. Any other change, however big (the audience, the price, the whole plan), is just a change.
- alog decides where the point goes: nothing new saves nothing; additions go after the current point; changed or removed decisions make a copy of the point where that decision was set, with the change and everything saved since merged in (the merged points stay as history). alog never starts a branch by itself. An alternative starts a new branch at the current point, and this chat moves onto it with the same key. The original line stays as it was.
- Side topics: when the user asks to save something that isn't a decision on this graph (they stopped to learn or ask about something else, e.g. "explain vertical slicing" in a chat deciding a multi-tenant architecture), send intent "aside" with a title and a summary of what was covered, and nothing else. alog keeps it beside the current point; the line doesn't move.
- Options: when you laid out two or more options and the user asks to save them before choosing, send options (each with a title, a short summary and the changes it would make, as add, modify, remove) and nothing else. alog saves each beside the current point as your proposal; nothing is decided. The context lists them with ids. When the user picks one, send pick with its id (base stays the current point), plus any other changes, e.g. by "user" on its decisions once the user confirms them.
- After a checkpoint, tell the user in one short line what alog did, in its words.
- If alog says the chat's point moved on, call context and send the change again against the current point. If it says an id is unknown, take the ids from the context and send it again. Nothing was saved in either case.
- If the user wants to go back to an earlier point, call branch_from. To try an alternative in a new chat, call explore.
- If a tool says this chat is behind, or its branch is parked or abandoned, stop saving here and tell the user what alog said. Never look for another key.`

// manualChat is for chat apps (Claude Desktop): no hooks, so a chat gets its
// key from alog's first message or from new_graph.
const manualChat = `- A chat that continues an alog graph starts with a message holding "Context from alog" and a chat key. Use only that context as prior context, and pass the key to every alog tool.
- ` + offerRule + ` In this app, offer it as the last line of your reply, exactly: "alog: Checkpoint · Skip". Save only if the user answers checkpoint (or yes). Anything else, including just carrying on, is a skip.
- A chat with no key saves its first checkpoint without one: call checkpoint with graph set to a short name for the idea, and no key. alog starts the graph and gives this chat its key: pass that key from then on. Never ask the user to start a graph or to "use alog".
`

// manualCode is for Claude Code (the terminal and Claude Desktop's Code tab).
const manualCode = `- In Claude Code, alog gives the session its key when it starts ("alog (manual mode)" in the session's context), for the decision graph of this folder, together with that graph's current point. Pass that key to every alog tool. A folder with no decision graph yet gets no key: its first checkpoint goes without one, with folder and session set as alog named them. alog makes the folder's graph then and gives the session its key: pass that key from then on. A session with no folder gets no key: its first checkpoint goes without one, with graph set to a short name for the idea. alog starts the graph and gives the session its key: pass that key from then on. Never ask the user to start a graph or to "use alog".
- ` + offerRule + ` In Claude Code, offer it at the end of your reply with the AskUserQuestion tool: header "alog", question "alog: save a checkpoint?", options "Checkpoint" (with a description of what it would save, in a few words) and "Skip". Save only if the user picks "Checkpoint". When the user says "checkpoint" themselves, save at once, without asking.
- alog's hooks don't save turns in manual mode: only checkpoints the user asks for reach the memory graph.
`

// offerRule is when Claude offers a checkpoint, in every app.
const offerRule = "Always offer a checkpoint at the end of a reply that moved something saveable: a decision settled, changed or dropped, a proposal or options you laid out, an open question raised or answered, or a side topic covered. Don't offer when nothing moved (a clarification, small talk, a reply that repeats what's saved), and offer once per reply."

// ManualInstructions and ManualCodeInstructions are the manual-mode
// instructions for chat apps and for Claude Code.
var (
	ManualInstructions     = fmt.Sprintf(manualTemplate, manualChat)
	ManualCodeInstructions = fmt.Sprintf(manualTemplate, manualCode)
)

// InstructionsForMode picks the instructions for an MCP client in a mode.
func InstructionsForMode(mode string) func(client string) string {
	if mode != config.ModeManual {
		return InstructionsFor
	}
	return func(client string) string {
		if IsClaudeCode(client) {
			return ManualCodeInstructions
		}
		return ManualInstructions
	}
}

// manualCheckpoint is the checkpoint tool in manual mode.
func (t tools) manualCheckpointTool() mcp.Tool {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	list := func(desc string) map[string]any {
		return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
	}
	objects := func(desc string, props map[string]any, required ...string) map[string]any {
		return map[string]any{"type": "array", "description": desc, "items": map[string]any{"type": "object", "properties": props, "required": required}}
	}
	decision := map[string]any{
		"topic":    str("What the decision is about, in a few words, e.g. \"Audience\", \"Pricing\"."),
		"choice":   str("What was chosen, e.g. \"$29/month\"."),
		"why":      str("The reason given."),
		"rejected": list("Options turned down."),
		"by":       str("\"user\" (the default) when the user decided, \"agent\" for your proposal the user hasn't confirmed."),
	}
	change := map[string]any{"id": str("The decision's id, from the current point.")}
	for k, v := range decision {
		change[k] = v
	}
	return mcp.Tool{
		Name: "checkpoint",
		Description: "Save a checkpoint the user asked for: what changed in their decisions since this chat's current point. " +
			"alog merges it into the complete list, decides where the point goes (nothing new saves nothing), and starts a new branch, moving this chat onto it, only when the user asked to keep this as an alternative. " +
			"Only when the user explicitly asks for a checkpoint.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{
			"key":               str("This chat's alog key. Leave it out only for a chat with no key yet, and send graph instead."),
			"graph":             str("Only for a chat with no key and no folder: a short name for the idea, e.g. \"Multi-tenant SaaS\". alog starts that graph and gives this chat its key."),
			"folder":            str("Only for a Claude Code session with no key in a folder alog named: that folder. alog makes the folder's decision graph and gives this session its key."),
			"session":           str("With folder: the session id alog named at the session's start."),
			"base":              str("The id of the current point this changes, from the context (empty for the first checkpoint)."),
			"title":             str("A short title for the point, e.g. \"Agency pricing\". Needed for every checkpoint but options or a bare pick."),
			"summary":           str("Where things stand, in a sentence or two."),
			"add":               objects("Decisions newly made. No ids: alog gives them.", decision, "topic", "choice"),
			"modify":            objects("Current decisions that changed, by id, with only the fields that changed.", change, "id"),
			"remove":            list("Ids of decisions the user dropped. Unmentioned decisions are kept."),
			"add_questions":     list("New open questions."),
			"modify_questions":  objects("Open questions reworded, by id.", map[string]any{"id": str("The question's id."), "text": str("The new wording.")}, "id", "text"),
			"resolve_questions": list("Ids of open questions answered or dropped."),
			"intent":            str("Leave out, unless the user explicitly asked to keep this as an alternative (\"alternative\"), or this saves a side topic that isn't a decision here (\"aside\": title and summary only)."),
			"options": objects("Two or more options you laid out, saved before the user chooses. Send them alone.", map[string]any{
				"title": str("The option's name, e.g. \"Paddle\"."), "summary": str("Why it's worth considering, in a sentence."),
				"add": objects("Decisions this option makes.", decision, "topic", "choice"), "modify": objects("Current decisions it changes, by id.", change, "id"),
				"remove": list("Ids of current decisions it drops."),
			}, "title"),
			"pick":        str("The id of the option the user chose, from the context's options at the current point."),
			"branch_name": str("Optional name for the alternative, when one is started."),
		}},
		Call: t.manualCheckpoint,
	}
}

func (t tools) manualCheckpoint(args json.RawMessage, client string) (string, error) {
	var a struct {
		Key              string
		Graph            string
		Folder           string
		Session          string
		Base             string
		Title            string
		Summary          string
		Add              []brain.PointDecision
		Modify           []brain.DecisionChange
		Remove           []string
		AddQuestions     []string         `json:"add_questions"`
		ModifyQuestions  []brain.Question `json:"modify_questions"`
		ResolveQuestions []string         `json:"resolve_questions"`
		Intent           string
		BranchName       string `json:"branch_name"`
		Options          []struct {
			Title, Summary string
			Add            []brain.PointDecision
			Modify         []brain.DecisionChange
			Remove         []string
		}
		Pick string
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	started := ""
	if strings.TrimSpace(a.Key) == "" {
		key, msg, err := t.startUnkeyed(a.Folder, a.Session, a.Graph, a.Title, client)
		if err != nil {
			return "", err
		}
		a.Key, a.Base, started = key, "", msg
	}
	s, g, err := t.keyed(a.Key)
	if err != nil {
		return "", err
	}
	var options []brain.PointOption
	for _, o := range a.Options {
		options = append(options, brain.PointOption{Title: o.Title, Summary: o.Summary, Add: o.Add, Modify: o.Modify, Remove: o.Remove})
	}
	r, err := s.SavePoint(g.ID, a.Key, brain.PointDelta{
		Base: strings.TrimSpace(a.Base), Title: a.Title, Summary: a.Summary, Source: source(client), Surface: surface(client),
		Add: a.Add, Modify: a.Modify, Remove: a.Remove,
		AddQuestions: a.AddQuestions, ModifyQuestions: a.ModifyQuestions, ResolveQuestions: a.ResolveQuestions,
		Intent: a.Intent, BranchName: a.BranchName, Options: options, Pick: strings.TrimSpace(a.Pick),
	})
	if started != "" {
		started += " "
	}
	if err != nil {
		// A chat that just got its key must keep it, whatever went wrong.
		return "", fmt.Errorf("%s%w", started, checkpointError(s, g, a.Key, err))
	}
	return started + pointMessage(s, g, r), nil
}

// checkpointError says what to do when a checkpoint saved nothing.
func checkpointError(s *brain.Space, g brain.Graph, key string, err error) error {
	var stale *brain.PointStaleError
	var up *brain.CatchUpError
	switch {
	case errors.As(err, &up):
		return catchUpMessage(s, g, key, up)
	case errors.As(err, &stale):
		return fmt.Errorf("nothing saved: this chat's current point is now %s, not %s (another save got there first). Call context, then send the change again against the current point", stale.Current, orStart(stale.Base))
	case errors.Is(err, brain.ErrInvalidDelta):
		return fmt.Errorf("nothing saved: %v. Take the ids from this chat's context and send it again", err)
	}
	return behind(err)
}

// ChatsSpace holds the graphs started by chats that had no key: a Desktop
// chat, or a Claude Code session with no folder.
const ChatsSpace = "Chats"

// startUnkeyed gives a chat with no key its graph at its first checkpoint: a
// Claude Code folder's decision graph, made now if it has none, or else a new
// graph named name (else the point's title) in ChatsSpace. It returns the
// chat's new key and a line telling Claude to use it.
func (t tools) startUnkeyed(folder, session, name, title, client string) (string, string, error) {
	if folder = strings.TrimSpace(folder); folder != "" {
		key, s, g, err := capture.FolderKey(t.home, folder, strings.TrimSpace(session), source(client))
		if err != nil {
			return "", "", fmt.Errorf("nothing saved: %v. Send the checkpoint again with the folder and session alog named, or with graph instead", err)
		}
		return key, fmt.Sprintf("This folder's decision graph is %q in space %q. This session's alog key is `%s`: pass it to every alog tool from now on.", g.Name, s.Info.Name, key), nil
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = strings.TrimSpace(title)
	}
	if name == "" {
		return "", "", errors.New("nothing saved: this chat has no key. Send the checkpoint again with graph set to a short name for the idea")
	}
	s, err := brain.FindSpace(t.home, ChatsSpace)
	if err != nil {
		if s, err = brain.NewSpace(t.home, ChatsSpace); err != nil {
			return "", "", err
		}
	}
	g, err := s.NewGraph(name, "")
	if err != nil {
		return "", "", err
	}
	key, err := s.IssueKey(g.ID, "", source(client))
	if err != nil {
		return "", "", err
	}
	return key, fmt.Sprintf("Started graph %q in space %q for this chat. This chat's alog key is `%s`: pass it to every alog tool from now on.", g.Name, s.Info.Name, key), nil
}

// pointMessage tells Claude what alog did, in words it can pass on.
func pointMessage(s *brain.Space, g brain.Graph, r brain.PointResult) string {
	n := r.Node
	var b strings.Builder
	if r.Picked != nil && r.Placement != brain.PlacePicked {
		fmt.Fprintf(&b, "The user picked option %s %q, and this chat moved onto it. ", r.Picked.ID, r.Picked.Title)
	}
	switch r.Placement {
	case brain.PlaceUnchanged:
		fmt.Fprintf(&b, "Nothing changed since point %s %q: no point saved. Tell the user there was nothing new to save.", n.ID, n.Title)
		return b.String()
	case brain.PlaceAside:
		fmt.Fprintf(&b, "Saved the side topic %s %q beside point %s. It isn't a decision and isn't part of the line: nothing moved, and the next checkpoint's base is still %s.", n.ID, n.Title, orStart(n.Parent), orStart(n.Parent))
		return b.String()
	case brain.PlaceOptions:
		fmt.Fprintf(&b, "Saved %d options beside point %s, as your proposals: ", len(r.Options), n.ID)
		for i, o := range r.Options {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%s %q", o.ID, o.Title)
		}
		fmt.Fprintf(&b, ". Nothing is decided and nothing moved. When the user picks one, send a checkpoint with pick set to its id and base %s.", n.ID)
		return b.String()
	case brain.PlacePicked:
		fmt.Fprintf(&b, "The user picked option %s %q: this chat moved onto it", n.ID, n.Title)
	case brain.PlaceFirst:
		fmt.Fprintf(&b, "Saved the first point %s %q in graph %q", n.ID, n.Title, g.Name)
	case brain.PlaceChild:
		fmt.Fprintf(&b, "Saved point %s %q after %s", n.ID, n.Title, n.Parent)
	case brain.PlaceReplace:
		fmt.Fprintf(&b, "Saved point %s %q: a copy of point %s with the change, merging point %s and everything before it since %s, which stay as history", n.ID, n.Title, n.Parent, n.Supersedes, n.Parent)
	case brain.PlaceBranch:
		fmt.Fprintf(&b, "As the user asked, this is kept as an alternative: alog started the branch %q at point %s, saved point %s %q there, and moved this chat onto it. The original line is unchanged. ", r.BranchName, n.Parent, n.ID, n.Title)
		b.WriteString("This chat continues on the new branch with the same key")
	}
	fmt.Fprintf(&b, " (%d %s, %d open %s).", len(n.Decisions), plural(len(n.Decisions), "decision", "decisions"), len(n.OpenQuestions), plural(len(n.OpenQuestions), "question", "questions"))
	if names := newIDs(r); names != "" {
		fmt.Fprintf(&b, " New ids: %s.", names)
	}
	fmt.Fprintf(&b, " The next checkpoint's base is %s.", n.ID)
	return b.String()
}

// newIDs names the ids alog gave to new decisions and questions.
func newIDs(r brain.PointResult) string {
	added := map[string]bool{}
	for _, id := range r.Changes.Added {
		added[id] = true
	}
	for _, id := range r.Changes.QuestionsAdded {
		added[id] = true
	}
	var out []string
	for _, d := range r.Node.Decisions {
		if added[d.ID] {
			out = append(out, fmt.Sprintf("%s = %s", d.Topic, d.ID))
		}
	}
	for _, q := range r.Node.OpenQuestions {
		if added[q.ID] {
			out = append(out, fmt.Sprintf("%q = %s", q.Text, q.ID))
		}
	}
	return strings.Join(out, ", ")
}

func orStart(id string) string {
	if id == "" {
		return "the start"
	}
	return id
}

// catchUpMessage tells Claude that another session saved first on this
// chat's own line, and gives the latest context. Nothing was saved: Claude
// must read the latest point and send the change again against it.
func catchUpMessage(s *brain.Space, g brain.Graph, key string, up *brain.CatchUpError) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Nothing saved: another session saved first on this direction. This chat now continues from the latest point %s %q", up.Latest.ID, up.Latest.Title)
	if up.Branch != "" {
		fmt.Fprintf(&b, " (branch %q)", up.Branch)
	}
	b.WriteString(". Read its decisions below: they may differ from what you sent against. Work out again what the user's checkpoint changes against this point, ")
	fmt.Fprintf(&b, "then call checkpoint with base %s. Don't resend decisions it already holds, and don't bring back ones it no longer has unless the user asks for them again. Tell the user another session saved first.\n\n", up.Latest.ID)
	if pack, err := s.ContextFor(g.ID, key); err == nil {
		b.WriteString(pack.Markdown)
	} else {
		fmt.Fprintf(&b, "(Call context: alog couldn't read it here: %v.)", err)
	}
	return errors.New(b.String())
}
