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
	"alog/internal/engine"
	"alog/internal/store"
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

func reportCodeForget(res engine.ForgetResult) {
	if res.Commits == 0 {
		return
	}
	fmt.Printf("deleted %d %s (%d agent %s) from alog's history, with their notes, events and step snapshots\n",
		res.Commits, plural(res.Commits, "snapshot", "snapshots"), res.Turns, plural(res.Turns, "turn", "turns"))
	fmt.Println("  alog can't delete the agent's own transcripts (e.g. ~/.claude/projects): delete those sessions there if needed")
}

// cmdContext prints what a new chat from a node would know. A Claude Code
// session opened from a code node runs it when its context is too long for
// the link.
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
