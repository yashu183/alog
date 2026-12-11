package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"

	"alog/internal/config"
	"alog/internal/engine"
	"alog/internal/extract"
	"alog/internal/history"
	"alog/internal/record"
	"alog/internal/shadow"
	"alog/internal/view"
)

// startExtract runs `alog extract` for a finished turn as a detached process,
// so the agent's hook returns at once while the model takes its time. Problems
// go to .alog/errors.log.
func startExtract(eng *engine.Engine, hash string) {
	cfg, err := config.Load(eng.Store.Dir())
	if err != nil {
		eng.LogError(err)
		return
	}
	if !cfg.Extract.Background || cfg.Extract.Provider == config.ProviderOff {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		eng.LogError(err)
		return
	}
	cmd := exec.Command(exe, "extract", "--background", "--dir", eng.Store.Root, hash)
	cmd.Dir = eng.Store.Root
	detach(cmd)
	if err := cmd.Start(); err != nil {
		eng.LogError(fmt.Errorf("starting decision extraction: %w", err))
		return
	}
	_ = cmd.Process.Release()
}

func cmdExtract(args []string) error {
	fs := flag.NewFlagSet("extract", flag.ExitOnError)
	all := fs.Bool("all", false, "every turn not extracted yet (with --force: every turn)")
	force := fs.Bool("force", false, "extract again even if already done")
	verbose := fs.Bool("verbose", false, "also show what the model found but alog didn't keep")
	dryRun := fs.Bool("dry-run", false, "print the decisions without saving them")
	asJSON := fs.Bool("json", false, "print the decisions as JSON")
	provider := fs.String("provider", "", "override the provider: auto or ollama")
	model := fs.String("model", "", "override the Ollama model")
	think := fs.Bool("think", false, "let the model reason first (slower)")
	background := fs.Bool("background", false, "run quietly after a turn (used by alog itself)")
	dir := fs.String("dir", ".", "project directory")
	pos := parseArgs(fs, args)
	if len(pos) > 1 || (*all && len(pos) > 0) {
		return errors.New("usage: alog extract [ref | --all] [--force] [--dry-run] [--json]")
	}

	eng, err := engine.Open(*dir)
	if err != nil {
		return err
	}
	cfg, err := config.Load(eng.Store.Dir())
	if err != nil {
		return err
	}
	config.WarnOnce(eng.Store.Dir(), cfg, os.Stderr)
	if *provider != "" {
		if cfg.Extract.Provider, err = config.Provider(*provider); err != nil {
			return err
		}
	}
	if *model != "" {
		cfg.Extract.Model = *model
	}
	if *think {
		cfg.Extract.Think = true
	}
	if cfg.Extract.Provider == config.ProviderOff && !*background {
		cfg.Extract.Provider = config.ProviderAuto // an explicit run overrides "off"
	}

	if *background {
		// Errors are logged, never shown: nobody is watching this process.
		// No local model is normal, not an error: the turn simply stays
		// unextracted until `alog extract` runs with the model there.
		if err := extractBackground(eng, cfg, pos); err != nil && !errors.Is(err, extract.ErrNoModel) {
			eng.LogError(fmt.Errorf("decision extraction: %w", err))
		}
		return nil
	}

	var targets []shadow.Entry
	if *all {
		entries, err := eng.Repo.Log(0)
		if err != nil {
			return err
		}
		for i := len(entries) - 1; i >= 0; i-- { // oldest first
			n := record.Parse(entries[i].Note)
			if n.Kind == record.Turn && (*force || n.Extracted == "") {
				targets = append(targets, entries[i])
			}
		}
		if len(targets) == 0 {
			fmt.Println("Every turn has been extracted already (use --force to redo them).")
			return nil
		}
	} else {
		ref := ""
		if len(pos) == 1 {
			ref = pos[0]
		}
		e, _, err := history.Resolve(eng.Repo, ref)
		if err != nil {
			return err
		}
		targets = []shadow.Entry{e}
	}

	ctx := context.Background()
	color := colorEnabled()
	var results []map[string]any
	for i, e := range targets {
		n := record.Parse(e.Note)
		if !*asJSON {
			if len(targets) > 1 {
				fmt.Printf("[%d/%d] ", i+1, len(targets))
			}
			fmt.Printf("turn %d · %s · %s\n", n.Turn, short(e.Hash), engine.Truncate(engine.FirstLine(n.Prompt), 70))
		}
		res, err := extractOne(ctx, eng, cfg, e, n, !*dryRun)
		if errors.Is(err, extract.ErrNoModel) {
			return fmt.Errorf("%w. Start Ollama and pull %s, then run this again", err, cfg.Extract.Model)
		}
		if err != nil {
			if *all {
				fmt.Fprintf(os.Stderr, "  alog: %v\n", err)
				continue
			}
			return err
		}
		if *asJSON {
			results = append(results, map[string]any{"snapshot": e.Hash, "turn": n.Turn, "session": n.Session,
				"extractor": res.Extractor, "dropped": res.Dropped, "decisions": res.Decisions})
			continue
		}
		if len(res.Decisions) == 0 {
			fmt.Println("  no decisions found")
		} else {
			view.RenderDecisions(os.Stdout, res.Decisions, view.Options{Color: color})
		}
		if len(res.Dropped) > 0 {
			if *verbose {
				fmt.Println("  not kept:")
				for _, d := range res.Dropped {
					fmt.Printf("    ✗ %s (%s)\n", d.What, d.Reason)
				}
			}
		}
		if *dryRun {
			fmt.Println("  (dry run: not saved)")
		}
	}
	if *asJSON {
		return printJSON(results)
	}
	return nil
}

// extractBackground handles the run started after a turn: one hash, skipped
// if that turn was already extracted.
func extractBackground(eng *engine.Engine, cfg config.Config, pos []string) error {
	if len(pos) != 1 {
		return errors.New("background extraction needs a snapshot hash")
	}
	e, n, err := history.Resolve(eng.Repo, pos[0])
	if err != nil {
		return err
	}
	if n.Kind != record.Turn || n.Extracted != "" {
		return nil
	}
	_, err = extractOne(context.Background(), eng, cfg, e, n, true)
	return err
}

func extractOne(ctx context.Context, eng *engine.Engine, cfg config.Config, e shadow.Entry, n record.Note, save bool) (extract.Result, error) {
	in, err := extract.Gather(eng.Store, eng.Repo, e, n)
	if err != nil {
		return extract.Result{}, err
	}
	res, err := extract.Run(ctx, cfg.Extract, in)
	if err != nil {
		return res, err
	}
	if save {
		err = eng.SetExtractedTurn(e.Hash, n, res.Extractor, res.Decisions)
	}
	return res, err
}

func short(h string) string {
	if len(h) > 7 {
		return h[:7]
	}
	return h
}
