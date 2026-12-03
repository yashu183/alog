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
		dir := home
		if s.Info.Kind == brain.KindRepo {
			dir = filepath.Dir(s.Dir) // <repo>/.alog
		}
		cfg, err := config.Load(dir)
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
