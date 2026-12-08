package brainmcp

import (
	"context"
	"path/filepath"

	"alog/internal/brain"
	"alog/internal/config"
	"alog/internal/extract"
)

// Suggester reads the decisions in a checkpoint with the local model and
// stores them as suggestions for the user to confirm.
type Suggester func(ctx context.Context, s *brain.Space, gid, nid string) ([]brain.Suggestion, error)

// LocalModel is the Suggester that uses the extract settings: the project's
// .alog/config.json for a repo space, else config.json in alog's home.
func LocalModel(home string) Suggester {
	return func(ctx context.Context, s *brain.Space, gid, nid string) ([]brain.Suggestion, error) {
		n, err := s.Node(gid, nid)
		if err != nil {
			return nil, err
		}
		cfg, err := spaceConfig(home, s)
		if err != nil {
			return nil, err
		}
		props, src, err := extract.RunCheckpoint(ctx, cfg.Extract, n.Title, n.Summary, n.Questions)
		if err != nil {
			return nil, err
		}
		list := make([]brain.Suggestion, len(props))
		for i, p := range props {
			list[i] = brain.Suggestion{Choice: brain.Choice{Choice: p.Choice, Rejected: p.Rejected, Why: p.Why}, Evidence: p.Evidence, Source: src}
		}
		return s.Suggest(gid, n.ID, list)
	}
}

// spaceConfig loads the settings for space s: the project's .alog/config.json
// for a repo space, else config.json in alog's home.
func spaceConfig(home string, s *brain.Space) (config.Config, error) {
	dir := home
	if s.Info.Kind == brain.KindRepo {
		dir = filepath.Dir(s.Dir) // <repo>/.alog
	}
	return config.Load(dir)
}

// AutoDecide is the Suggester for checkpoints saved in the background (by an
// MCP chat or by capture): it finds the decisions with the local model and
// adds them to the graph at once, since the conversation already settled
// them. With "confirm": true in the extract settings, they wait for the user
// in the graph view instead.
func AutoDecide(home string) Suggester {
	return Accept(LocalModel(home), func(s *brain.Space) bool {
		cfg, err := spaceConfig(home, s)
		return err != nil || cfg.Extract.Confirm
	})
}

// Accept wraps find so the suggestions it stores are confirmed straight away,
// unless wait says the space's user wants to confirm them. It returns the
// suggestions still waiting.
func Accept(find Suggester, wait func(*brain.Space) bool) Suggester {
	return func(ctx context.Context, s *brain.Space, gid, nid string) ([]brain.Suggestion, error) {
		list, err := find(ctx, s, gid, nid)
		if err != nil || wait(s) {
			return list, err
		}
		var left []brain.Suggestion
		for _, x := range list {
			if _, err := s.ConfirmSuggestion(gid, x.ID, nil); err != nil {
				left = append(left, x) // e.g. the user moved to another branch meanwhile
			}
		}
		return left, nil
	}
}
