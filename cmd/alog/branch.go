package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"

	"alog/internal/brain"
	"alog/internal/brainmcp"
	"alog/internal/capture"
)

// cmdBranch manages a graph's branches: named lines of its tree, each
// selected, live, parked or abandoned (DESIGN.md, "Branches").
func cmdBranch(args []string) error {
	const usage = "usage: alog branch list | new <node> [--name N] | explore <node> [--name N] [--print] | select|park|abandon <branch> [--reason R] | resume <branch> | review | resolve --keep-branches|--adopt-head | resolve --repoint <branch> <node> | resolve --drop <branch>"
	if len(args) == 0 {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("branch", flag.ExitOnError)
	f := addSpaceFlags(fs)
	reason := fs.String("reason", "", "why (optional: recorded only if given)")
	name := fs.String("name", "", "the new branch's name")
	keep := fs.Bool(brain.KeepBranches, false, "put the head back where the branches say (the other line is kept, parked)")
	adopt := fs.Bool(brain.AdoptHead, false, "make graph.json's head the selected branch's tip (the old one becomes live)")
	repoint := fs.String("repoint", "", "branch whose tip was forgotten: point it at a node")
	drop := fs.String("drop", "", "branch whose tip was forgotten: delete its record")
	printOnly := fs.Bool("print", false, "explore: print the new chat's link instead of opening it")
	pos := parseArgs(fs, args[1:])
	s, g, err := openGraph(f)
	if err != nil {
		return err
	}
	show := func(b brain.Branch, what string) error {
		if *f.json {
			return printJSON(b)
		}
		fmt.Printf("%s branch %q (%s), now %s, tip %s\n", what, b.Name, b.ID, b.Status, b.Tip)
		return nil
	}
	one := func() (string, error) {
		if len(pos) != 1 {
			return "", fmt.Errorf("usage: alog branch %s <branch>", args[0])
		}
		return pos[0], nil
	}
	switch args[0] {
	case "list", "review":
		info, err := s.Branches(g.ID)
		if err != nil {
			return err
		}
		if *f.json {
			return printJSON(info)
		}
		if args[0] == "list" {
			if !info.Recorded && len(info.Branches) > 0 {
				fmt.Println("(worked out from the tree: nothing is recorded until a branch is selected, parked, abandoned, resumed or created)")
			}
			for _, b := range info.Branches {
				mark := map[string]string{brain.Selected: "◉", brain.Live: "●", brain.Parked: "◌", brain.Abandoned: "○"}[b.Status]
				line := fmt.Sprintf("%s %s  %-28s %-9s tip %s", mark, b.ID, b.Name, b.Status, b.Tip)
				if b.Fork != "" {
					line += ", from " + b.Fork
				}
				if b.Reason != "" {
					line += "  — " + b.Reason
				}
				fmt.Println(line)
			}
		}
		for _, r := range info.Recovered {
			fmt.Println("recovered:", r)
		}
		if info.Review == nil {
			if args[0] == "review" {
				fmt.Println("nothing needs review")
			}
			return nil
		}
		r := info.Review
		fmt.Printf("\nthis graph needs review: writes to it are refused until it's resolved\n")
		for _, p := range r.Problems {
			fmt.Println("  -", p)
		}
		if r.HeadMismatch {
			fmt.Printf("  head by the branches: %s · head in graph.json: %s\n", r.BranchesHead, r.GraphHead)
			if len(r.Between) > 0 {
				fmt.Printf("  nodes on graph.json's line that no branch reaches: %s\n", strings.Join(r.Between, ", "))
			}
			fmt.Printf("resolve with one of (no node is deleted either way):\n  alog branch resolve --%s   head back where the branches say, the other line kept as a parked branch\n  alog branch resolve --%s     graph.json's head becomes the selected branch, the old one stays live\n", brain.KeepBranches, brain.AdoptHead)
		}
		if len(r.Missing) > 0 {
			fmt.Println("for a branch whose tip is gone: alog branch resolve --repoint <branch> <node>, or --drop <branch>")
		}
		return nil
	case "new":
		if len(pos) != 1 {
			return errors.New("usage: alog branch new <node> [--name N]")
		}
		b, err := s.NewBranch(g.ID, pos[0], *name)
		if err != nil {
			return err
		}
		return show(b, "started live")
	case "explore":
		if len(pos) != 1 {
			return errors.New("usage: alog branch explore <node> [--name N] [--print]")
		}
		x, err := s.Explore(g.ID, pos[0], *name, "cli")
		if err != nil {
			return err
		}
		home, err := brain.Home()
		if err != nil {
			return err
		}
		_, link, app := capture.ExploreChat(home, s, g.ID, x)
		if *f.json {
			return printJSON(map[string]any{"branch": x.Branch, "link": link, "app": app})
		}
		if err := show(x.Branch, "started live"); err != nil {
			return err
		}
		if *printOnly {
			fmt.Println(link)
			return nil
		}
		chat := "Claude Desktop chat"
		if app == "code" {
			chat = "Claude Code session"
		}
		if err := brainmcp.OpenURL(link); err != nil {
			return fmt.Errorf("couldn't open Claude Desktop (%w). Open this link instead: %s", err, link)
		}
		fmt.Printf("opened a new %s on it (%d %s remembered). The head and every other chat stay as they are.\n", chat, len(x.Pack.Path), plural(len(x.Pack.Path), "node", "nodes"))
		return nil
	case "select":
		ref, err := one()
		if err != nil {
			return err
		}
		b, err := s.SelectBranch(g.ID, ref, *reason)
		if err != nil {
			return err
		}
		return show(b, "selected")
	case "park", "abandon":
		ref, err := one()
		if err != nil {
			return err
		}
		var b brain.Branch
		if args[0] == "park" {
			b, err = s.ParkBranch(g.ID, ref, *reason)
		} else {
			b, err = s.AbandonBranch(g.ID, ref, *reason)
		}
		if err != nil {
			return err
		}
		return show(b, args[0]+"ed:")
	case "resume":
		ref, err := one()
		if err != nil {
			return err
		}
		b, err := s.ResumeBranch(g.ID, ref)
		if err != nil {
			return err
		}
		return show(b, "resumed")
	case "resolve":
		switch {
		case *keep:
			err = s.ResolveHead(g.ID, brain.KeepBranches)
		case *adopt:
			err = s.ResolveHead(g.ID, brain.AdoptHead)
		case *repoint != "":
			if len(pos) != 1 {
				return errors.New("usage: alog branch resolve --repoint <branch> <node>")
			}
			var b brain.Branch
			if b, err = s.RepointBranch(g.ID, *repoint, pos[0]); err == nil {
				return show(b, "repointed")
			}
		case *drop != "":
			var b brain.Branch
			if b, err = s.DropBranch(g.ID, *drop); err == nil {
				fmt.Printf("dropped the record of branch %q\n", b.Name)
				return nil
			}
		default:
			return errors.New(usage)
		}
		if err != nil {
			return err
		}
		fmt.Println("resolved: alog branch review shows what's left")
		return nil
	}
	return errors.New(usage)
}
