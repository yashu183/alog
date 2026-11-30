package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"alog/internal/engine"
	"alog/internal/index"
	"alog/internal/view"
)

func cmdSearch(args []string) error {
	fs := flag.NewFlagSet("search", flag.ExitOnError)
	limit := fs.Int("n", 20, "max results (0 = all)")
	asJSON := fs.Bool("json", false, "print results as JSON")
	dir := fs.String("dir", ".", "project directory")
	pos := parseArgs(fs, args)
	q := index.ParseQuery(strings.Join(pos, " "))
	if q.Empty() {
		return errors.New(`usage: alog search <words> [file:F] [agent:A] [session:S] [kind:K] [is:effect|inferred|logged] [-n N] [--json]
  words must all appear (in prompts, decisions, rejected options, summaries, file paths or flagged actions);
  "quote" a phrase`)
	}
	eng, err := engine.Open(*dir)
	if err != nil {
		return err
	}
	idx, err := index.Load(eng.Repo, eng.Store.Dir())
	if err != nil {
		return err
	}
	all := idx.Search(q, 0)
	hits := all
	if *limit > 0 && len(hits) > *limit {
		hits = hits[:*limit]
	}
	if *asJSON {
		if hits == nil {
			hits = []index.Hit{}
		}
		return printJSON(hits)
	}
	if len(hits) == 0 {
		fmt.Println("No matches.")
		return nil
	}
	view.RenderHits(os.Stdout, hits, q.Words, view.Options{Color: colorEnabled()})
	if len(all) > len(hits) {
		fmt.Printf("\n%d more (use -n 0 for all)\n", len(all)-len(hits))
	}
	return nil
}
