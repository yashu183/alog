package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"alog/internal/brain"
	"alog/internal/brainmcp"
	"alog/internal/engine"
	"alog/internal/store"
	"alog/internal/view"
)

// listFlag collects a flag given more than once (--rejected a --rejected b).
type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ", ") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// spaceFlags are shared by every memory-graph command.
type spaceFlags struct {
	space, graph *string
	json         *bool
}

func addSpaceFlags(fs *flag.FlagSet) spaceFlags {
	return spaceFlags{
		space: fs.String("space", "", "space name (default: $ALOG_SPACE, else the alog repo you're in)"),
		graph: fs.String("graph", "", "graph name or id (default: the one in use)"),
		json:  fs.Bool("json", false, "print JSON"),
	}
}

// openSpace finds the space a command works on: --space, then $ALOG_SPACE,
// then the repo alog tracks around the current directory.
func openSpace(name string) (*brain.Space, error) {
	if name == "" {
		name = os.Getenv("ALOG_SPACE")
	}
	if name != "" {
		home, err := brain.Home()
		if err != nil {
			return nil, err
		}
		return brain.FindSpace(home, name)
	}
	if st, err := store.Find("."); err == nil {
		return brain.OpenRepoSpace(st.Root)
	}
	return nil, errors.New("which space? pass --space NAME (alog space list shows them), or run this inside a repo alog tracks")
}

func openGraph(f spaceFlags) (*brain.Space, brain.Graph, error) {
	s, err := openSpace(*f.space)
	if err != nil {
		return nil, brain.Graph{}, err
	}
	if *f.graph != "" {
		g, err := s.Graph(*f.graph)
		return s, g, err
	}
	if g, ok := s.Current(); ok {
		return s, g, nil
	}
	return s, brain.Graph{}, fmt.Errorf("no graph in use in space %q: start one with alog graph new NAME, or pass --graph", s.Info.Name)
}

// ---------------------------------------------------------------------------
// alog space

func cmdSpace(args []string) error {
	const usage = "usage: alog space new <name> | list | forget <name> [--yes]"
	if len(args) == 0 {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("space", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "print JSON")
	yes := fs.Bool("yes", false, "don't ask (forget)")
	pos := parseArgs(fs, args[1:])
	home, err := brain.Home()
	if err != nil {
		return err
	}
	switch args[0] {
	case "new":
		if len(pos) == 0 {
			return errors.New("usage: alog space new <name>")
		}
		s, err := brain.NewSpace(home, strings.Join(pos, " "))
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(s.Info)
		}
		fmt.Printf("created space %q in %s\n", s.Info.Name, s.Dir)
		fmt.Printf("  next: alog graph new <idea> --space %q\n", s.Info.Name)
		return nil
	case "list":
		spaces, err := brain.ListSpaces(home)
		if err != nil {
			return err
		}
		if *asJSON {
			out := []map[string]any{}
			for _, s := range spaces {
				gs, _ := s.Graphs()
				out = append(out, map[string]any{"name": s.Info.Name, "kind": s.Info.Kind, "dir": s.Dir, "graphs": len(gs), "current": s.Info.Current})
			}
			return printJSON(out)
		}
		if len(spaces) == 0 {
			fmt.Println("no spaces yet: alog space new <name>")
			return nil
		}
		for _, s := range spaces {
			gs, _ := s.Graphs()
			cur := ""
			if g, ok := s.Current(); ok {
				cur = ", using " + g.Name
			}
			fmt.Printf("%s  (%d %s%s)\n", s.Info.Name, len(gs), plural(len(gs), "graph", "graphs"), cur)
		}
		return nil
	case "forget":
		if len(pos) == 0 {
			return errors.New("usage: alog space forget <name> [--yes]")
		}
		s, err := brain.FindSpace(home, strings.Join(pos, " "))
		if err != nil {
			return err
		}
		gs, _ := s.Graphs()
		fmt.Printf("This deletes space %q and its %d %s for good. It can't be undone.\n", s.Info.Name, len(gs), plural(len(gs), "graph", "graphs"))
		if !*yes && !confirmWord("forget") {
			return errors.New("nothing deleted")
		}
		if err := s.Remove(); err != nil {
			return err
		}
		fmt.Printf("forgot space %q\n", s.Info.Name)
		return nil
	}
	return errors.New(usage)
}

// ---------------------------------------------------------------------------
// alog graph

func cmdGraph(args []string) error {
	const usage = "usage: alog graph new <name> [--branch B] | list | use <graph> | rename <graph> <name> | forget <graph> [--yes]"
	if len(args) == 0 {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("graph", flag.ExitOnError)
	f := addSpaceFlags(fs)
	branch := fs.String("branch", "", "git branch this graph follows (repo spaces)")
	yes := fs.Bool("yes", false, "don't ask (forget)")
	pos := parseArgs(fs, args[1:])
	s, err := openSpace(*f.space)
	if err != nil {
		return err
	}
	switch args[0] {
	case "new":
		if len(pos) == 0 {
			return errors.New("usage: alog graph new <name> [--branch B]")
		}
		g, err := s.NewGraph(strings.Join(pos, " "), *branch)
		if err != nil {
			return err
		}
		if *f.json {
			return printJSON(g)
		}
		fmt.Printf("started graph %q (%s) in space %q, now in use\n", g.Name, g.ID, s.Info.Name)
		fmt.Println("  it starts with no context: nothing from other graphs carries over")
		return nil
	case "list":
		gs, err := s.Graphs()
		if err != nil {
			return err
		}
		if *f.json {
			if gs == nil {
				gs = []brain.Graph{}
			}
			return printJSON(gs)
		}
		if len(gs) == 0 {
			fmt.Printf("no graphs in space %q yet: alog graph new <name>\n", s.Info.Name)
			return nil
		}
		for _, g := range gs {
			nodes, _ := s.Nodes(g.ID)
			mark := "  "
			if g.ID == s.Info.Current {
				mark = "* "
			}
			extra := ""
			if g.Branch != "" {
				extra = ", branch " + g.Branch
			}
			fmt.Printf("%s%s  %s  (%d %s%s)\n", mark, g.ID, g.Name, len(nodes), plural(len(nodes), "node", "nodes"), extra)
		}
		return nil
	case "use":
		if len(pos) != 1 {
			return errors.New("usage: alog graph use <graph>")
		}
		g, err := s.Graph(pos[0])
		if err != nil {
			return err
		}
		if err := s.Use(g.ID); err != nil {
			return err
		}
		fmt.Printf("using graph %q\n", g.Name)
		return nil
	case "rename":
		if len(pos) < 2 {
			return errors.New("usage: alog graph rename <graph> <new name>")
		}
		g, err := s.Graph(pos[0])
		if err != nil {
			return err
		}
		g, err = s.Rename(g.ID, strings.Join(pos[1:], " "))
		if err != nil {
			return err
		}
		fmt.Printf("renamed to %q\n", g.Name)
		return nil
	case "forget":
		if len(pos) != 1 {
			return errors.New("usage: alog graph forget <graph> [--yes]")
		}
		g, err := s.Graph(pos[0])
		if err != nil {
			return err
		}
		nodes, _ := s.Nodes(g.ID)
		fmt.Printf("This deletes graph %q and its %d %s for good. It can't be undone.\n", g.Name, len(nodes), plural(len(nodes), "node", "nodes"))
		if !*yes && !confirmWord("forget") {
			return errors.New("nothing deleted")
		}
		if eng := repoEngine(s); eng != nil {
			res, err := eng.ForgetGraph(s, g.ID)
			if err != nil {
				return err
			}
			reportCodeForget(res)
		} else if err := s.ForgetGraph(g.ID); err != nil {
			return err
		}
		fmt.Printf("forgot graph %q\n", g.Name)
		return nil
	}
	return errors.New(usage)
}

// ---------------------------------------------------------------------------
// alog node

func cmdNode(args []string) error {
	const usage = "usage: alog node add <title> | show <node> | use <node> | edit <node> | forget <node> | copy <node> --to <graph>"
	if len(args) == 0 {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("node", flag.ExitOnError)
	f := addSpaceFlags(fs)
	kind := fs.String("kind", "", "idea, decision or note (add; default idea, or decision with --decide)")
	summary := fs.String("summary", "", "what this node remembers")
	title := fs.String("title", "", "new title (edit)")
	parent := fs.String("parent", "", "parent node (add; default the head, and anything else is refused)")
	decide := fs.String("decide", "", "the choice made (a decision)")
	why := fs.String("why", "", "why it was chosen")
	var rejected, questions listFlag
	fs.Var(&rejected, "rejected", "an option that was turned down (repeatable)")
	fs.Var(&questions, "question", "an open question (repeatable)")
	to := fs.String("to", "", "graph to copy into (copy)")
	yes := fs.Bool("yes", false, "don't ask (forget)")
	pos := parseArgs(fs, args[1:])
	s, g, err := openGraph(f)
	if err != nil {
		return err
	}
	color := colorEnabled()

	switch args[0] {
	case "add":
		n := brain.Node{Kind: brain.Kind(*kind), Title: strings.Join(pos, " "), Summary: *summary, Questions: questions, Source: "cli"}
		if *decide != "" {
			n.Decision = &brain.Choice{Choice: *decide, Rejected: rejected, Why: *why}
			if n.Kind == "" {
				n.Kind = brain.Decision
			}
		}
		n.Parent = g.Head
		if *parent != "" {
			p, err := s.Node(g.ID, *parent)
			if err != nil {
				return err
			}
			n.Parent = p.ID
		}
		if pack, err := s.Context(g.ID, n.Parent); err == nil {
			n.Fingerprint = pack.Fingerprint
		}
		n, err = s.Add(g.ID, n)
		if err != nil {
			return err
		}
		if *f.json {
			return printJSON(n)
		}
		fmt.Printf("added %s %s %q to graph %q (now the head)\n", n.Kind, n.ID, n.Title, g.Name)
		return nil

	case "show":
		n, err := nodeArg(s, g, pos)
		if err != nil {
			return err
		}
		status := nodeStatus(s, g, n)
		if *f.json {
			return printJSON(map[string]any{"node": n, "status": status})
		}
		view.RenderNode(os.Stdout, n, status, view.Options{Color: color})
		return nil

	case "use":
		n, err := nodeArg(s, g, pos)
		if err != nil {
			return err
		}
		prev := g.Head
		if eng := repoEngine(s); eng != nil && n.Kind == brain.Code {
			// A code node: the project's files go back to its snapshot.
			plan, _, err := planRewind(eng, n.Snapshot)
			if err != nil {
				return err
			}
			if !*f.json {
				printPlan(eng, plan, true)
			}
			if !plan.NothingToDo && !*yes && !confirm("\nPut the files back and continue from here?") {
				return errors.New("cancelled")
			}
			if _, err := eng.ActivateNode(s, g.ID, n.ID); err != nil {
				return err
			}
		} else if prev, err = s.Activate(g.ID, n.ID); err != nil {
			return err
		}
		if *f.json {
			return printJSON(map[string]string{"head": n.ID, "previous": prev})
		}
		fmt.Printf("continuing from %s %q: it's the head of graph %q now\n", n.ID, n.Title, g.Name)
		if prev != "" && prev != n.ID {
			if ok, _ := s.IsActive(g.ID, prev); !ok {
				fmt.Printf("  %s and the nodes after it are inactive (still there, alog node use %s brings them back)\n", prev, prev)
			}
		}
		fmt.Println("  start a new chat from here: alog context | pbcopy, then paste it")
		return nil

	case "edit":
		n, err := nodeArg(s, g, pos)
		if err != nil {
			return err
		}
		set := map[string]bool{}
		fs.Visit(func(fl *flag.Flag) { set[fl.Name] = true })
		n, err = s.Edit(g.ID, n.ID, func(e *brain.Node) {
			if set["title"] {
				e.Title = *title
			}
			if set["summary"] {
				e.Summary = *summary
			}
			if set["question"] {
				e.Questions = questions
			}
			if set["decide"] || set["rejected"] || set["why"] {
				d := brain.Choice{}
				if e.Decision != nil {
					d = *e.Decision
				}
				if set["decide"] {
					d.Choice = *decide
				}
				if set["rejected"] {
					d.Rejected = rejected
				}
				if set["why"] {
					d.Why = *why
				}
				e.Decision = &d
			}
		})
		if err != nil {
			return err
		}
		if *f.json {
			return printJSON(n)
		}
		fmt.Printf("updated %s %q (the old text is gone)\n", n.ID, n.Title)
		return nil

	case "forget":
		n, err := nodeArg(s, g, pos)
		if err != nil {
			return err
		}
		gone, err := s.Subtree(g.ID, n.ID)
		if err != nil {
			return err
		}
		fmt.Printf("This deletes %d %s for good. It can't be undone:\n", len(gone), plural(len(gone), "node", "nodes"))
		for _, x := range gone {
			fmt.Printf("  %s  %s\n", x.ID, x.Title)
		}
		if !*yes && !confirmWord("forget") {
			return errors.New("nothing deleted")
		}
		if eng := repoEngine(s); eng != nil {
			res, err := eng.ForgetNodes(s, g.ID, n.ID)
			if err != nil {
				return err
			}
			gone = res.Nodes
			reportCodeForget(res)
		} else if gone, err = s.Forget(g.ID, n.ID); err != nil {
			return err
		}
		fmt.Printf("forgot %d %s\n", len(gone), plural(len(gone), "node", "nodes"))
		if g2, err := s.Graph(g.ID); err == nil {
			if g2.Head == "" {
				fmt.Println("  the graph is empty now")
			} else if g2.Head != g.Head {
				fmt.Printf("  the head moved to %s\n", g2.Head)
			}
		}
		return nil

	case "copy":
		n, err := nodeArg(s, g, pos)
		if err != nil {
			return err
		}
		if *to == "" {
			return errors.New("usage: alog node copy <node> --to <graph>")
		}
		dst, err := s.Graph(*to)
		if err != nil {
			return err
		}
		c, err := s.Copy(g.ID, n.ID, dst.ID)
		if err != nil {
			return err
		}
		if *f.json {
			return printJSON(c)
		}
		fmt.Printf("copied %q into graph %q as %s (an independent copy)\n", c.Title, dst.Name, c.ID)
		return nil
	}
	return errors.New(usage)
}

func nodeArg(s *brain.Space, g brain.Graph, pos []string) (brain.Node, error) {
	if len(pos) != 1 {
		return brain.Node{}, errors.New("name one node (its id, or the start of it)")
	}
	return s.Node(g.ID, pos[0])
}

func nodeStatus(s *brain.Space, g brain.Graph, n brain.Node) string {
	if n.ID == g.Head {
		return "head"
	}
	if ok, _ := s.IsActive(g.ID, n.ID); ok {
		return "active"
	}
	return "inactive"
}

// ---------------------------------------------------------------------------
// alog tree, alog context

func cmdTree(args []string) error {
	fs := flag.NewFlagSet("tree", flag.ExitOnError)
	f := addSpaceFlags(fs)
	parseArgs(fs, args)
	s, g, err := openGraph(f)
	if err != nil {
		return err
	}
	nodes, err := s.Nodes(g.ID)
	if err != nil {
		return err
	}
	path, err := s.ActivePath(g.ID)
	if err != nil {
		return err
	}
	active := map[string]bool{}
	for _, n := range path {
		active[n.ID] = true
	}
	if *f.json {
		type item struct {
			brain.Node
			Status string `json:"status"`
		}
		out := struct {
			Space string      `json:"space"`
			Graph brain.Graph `json:"graph"`
			Nodes []item      `json:"nodes"`
		}{Space: s.Info.Name, Graph: g, Nodes: []item{}}
		for _, n := range nodes {
			st := "inactive"
			if n.ID == g.Head {
				st = "head"
			} else if active[n.ID] {
				st = "active"
			}
			out.Nodes = append(out.Nodes, item{n, st})
		}
		return printJSON(out)
	}
	view.RenderTree(os.Stdout, g, nodes, active, view.Options{Color: colorEnabled()})
	return nil
}

func cmdContext(args []string) error {
	fs := flag.NewFlagSet("context", flag.ExitOnError)
	f := addSpaceFlags(fs)
	pos := parseArgs(fs, args)
	s, g, err := openGraph(f)
	if err != nil {
		return err
	}
	nid := ""
	if len(pos) > 0 {
		n, err := s.Node(g.ID, pos[0])
		if err != nil {
			return err
		}
		nid = n.ID
	}
	pack, err := s.Context(g.ID, nid)
	if err != nil {
		return err
	}
	if *f.json {
		return printJSON(pack)
	}
	fmt.Print(pack.Markdown)
	return nil
}

// confirmWord asks the user to type a word, for actions that can't be undone.
func confirmWord(word string) bool {
	if fi, err := os.Stdin.Stat(); err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		fmt.Println("(no terminal to ask: pass --yes)")
		return false
	}
	fmt.Printf("Type %s to confirm: ", word)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.TrimSpace(line) == word
}

// cmdOpen starts a new Claude Desktop chat from a node: the node becomes the
// head ("continue from here"), and the chat opens prefilled with what it
// remembers and its chat key.
func cmdOpen(args []string) error {
	fs := flag.NewFlagSet("open", flag.ExitOnError)
	f := addSpaceFlags(fs)
	printOnly := fs.Bool("print", false, "print the claude:// link instead of opening it")
	seedOnly := fs.Bool("seed", false, "print the first message instead of opening it (to paste anywhere)")
	code := fs.Bool("code", false, "open a Claude Code session in the project (the default from a code node)")
	yes := fs.Bool("yes", false, "don't ask before putting files back (from a code node)")
	pos := parseArgs(fs, args)
	s, g, err := openGraph(f)
	if err != nil {
		return err
	}
	tip := g.Head
	if len(pos) > 0 {
		n, err := s.Node(g.ID, pos[0])
		if err != nil {
			return err
		}
		if n.ID != g.Head {
			if eng := repoEngine(s); eng != nil && n.Kind == brain.Code {
				// The project's files go back to the node's snapshot first.
				plan, _, err := planRewind(eng, n.Snapshot)
				if err != nil {
					return err
				}
				printPlan(eng, plan, true)
				if !plan.NothingToDo && !*yes && !confirm("\nPut the files back and continue from here?") {
					return errors.New("cancelled")
				}
				if _, err := eng.ActivateNode(s, g.ID, n.ID); err != nil {
					return err
				}
			} else if _, err := s.Activate(g.ID, n.ID); err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "continuing from %s %q: nodes after it are inactive now\n", n.ID, n.Title)
		}
		tip = n.ID
	}
	pack, err := s.Context(g.ID, tip)
	if err != nil {
		return err
	}
	var seed, link string
	if eng := repoEngine(s); eng != nil && (*code || tipKind(s, g.ID, tip) == brain.Code) {
		// A new Claude Code session in the project: alog's hooks bind it to
		// the head when it starts, so it needs no chat key.
		seed = brain.CodeSeed(pack)
		link = brain.NewCodeURL(seed, eng.Store.Root)
	} else {
		key, err := s.IssueKey(g.ID, tip, "cli")
		if err != nil {
			return err
		}
		seed = brain.Seed(pack, key)
		link = brain.NewChatURL(seed)
	}
	switch {
	case *seedOnly:
		fmt.Print(seed)
	case *printOnly:
		fmt.Println(link)
	default:
		if err := brainmcp.OpenURL(link); err != nil {
			return fmt.Errorf("couldn't open Claude Desktop (%w). Paste this instead: alog open --seed", err)
		}
		app := "Claude Desktop chat"
		if strings.HasPrefix(link, "claude://code/") {
			app = "Claude Code session"
		}
		fmt.Printf("opened a new %s from %q (%d %s remembered). Review the message and send it.\n", app, g.Name, len(pack.Path), plural(len(pack.Path), "node", "nodes"))
	}
	return nil
}

// repoEngine is the project engine of a repo space, or nil for an ideation
// space. Code nodes need it: their snapshots live in the project's shadow repo.
func repoEngine(s *brain.Space) *engine.Engine {
	if s.Info.Kind != brain.KindRepo {
		return nil
	}
	eng, err := engine.Open(filepath.Dir(filepath.Dir(s.Dir))) // <repo>/.alog/brain
	if err != nil {
		return nil
	}
	return eng
}

func tipKind(s *brain.Space, gid, nid string) brain.Kind {
	if n, err := s.Node(gid, nid); err == nil {
		return n.Kind
	}
	return ""
}

func reportCodeForget(res engine.ForgetResult) {
	if res.Commits == 0 {
		return
	}
	fmt.Printf("deleted %d %s (%d agent %s) from alog's history, with their notes, events and step snapshots\n",
		res.Commits, plural(res.Commits, "snapshot", "snapshots"), res.Turns, plural(res.Turns, "turn", "turns"))
	fmt.Println("  alog can't delete the agent's own transcripts (e.g. ~/.claude/projects): delete those sessions there if needed")
}
