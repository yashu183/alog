// Package extract infers the decisions an agent made in a turn from what it
// wrote, using a local model (Ollama) or, without one, a simple heuristic.
//
// Every inferred decision carries the sentence it came from (evidence), and
// decisions whose evidence isn't really in the turn's text are dropped: small
// models are good at inventing plausible decisions.
package extract

import (
	"context"
	"fmt"
	"time"

	"alog/internal/config"
	"alog/internal/event"
)

// Result is the outcome of extracting one turn.
type Result struct {
	Decisions []event.DecisionPayload
	Extractor string    // "model:<name>" or "heuristic"
	Dropped   []Dropped // model decisions dropped for missing evidence
	Note      string    // why a fallback was used, if one was
}

// Run extracts decisions from in using the configured provider.
func Run(ctx context.Context, c config.Extract, in Input) (Result, error) {
	o := Ollama{URL: c.URL, Model: c.Model, Think: c.Think}
	switch c.Provider {
	case config.ProviderOff:
		return Result{}, fmt.Errorf("extraction is off in .alog/%s", config.FileName)
	case config.ProviderHeuristic:
		return Result{Decisions: FromHeuristic(in), Extractor: HeuristicSource}, nil
	case config.ProviderAuto:
		if err := o.Available(ctx); err != nil {
			return Result{Decisions: FromHeuristic(in), Extractor: HeuristicSource, Note: err.Error()}, nil
		}
	}
	// ollama, or auto with the model available
	ctx, cancel := context.WithTimeout(ctx, time.Duration(c.TimeoutSeconds)*time.Second)
	defer cancel()
	ds, dropped, err := FromModel(ctx, o, in)
	if err != nil {
		return Result{}, err
	}
	return Result{Decisions: ds, Extractor: "model:" + c.Model, Dropped: dropped}, nil
}
