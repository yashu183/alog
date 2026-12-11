package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"time"

	"alog/internal/brain"
	"alog/internal/config"
	"alog/internal/engine"
	"alog/internal/event"
	"alog/internal/record"
	"alog/internal/store"
)

// cmdRun wraps any agent command. With no hooks to tell it what happens, alog
// watches the files: a turn starts when files begin to change and ends after
// a quiet period. The agent can still log decisions through `alog mcp`, which
// finds this run through ALOG_SESSION.
func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	agent := fs.String("agent", "", "agent name to record (default: the command's name)")
	quiet := fs.Duration("quiet", 10*time.Second, "how long files must stay unchanged to end a turn")
	poll := fs.Duration("poll", 2*time.Second, "how often to check for changes")
	dir := fs.String("dir", ".", "project directory")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: alog run [--agent NAME] [--quiet 10s] [--dir D] -- <command> [args...]")
		fs.PrintDefaults()
	}
	_ = fs.Parse(args)
	command := fs.Args()
	if len(command) == 0 {
		fs.Usage()
		return errors.New("no command given")
	}
	if *quiet < *poll {
		*quiet = *poll
	}

	eng, err := engine.Open(*dir)
	if errors.Is(err, store.ErrNotInitialized) {
		if eng, err = engine.Init(*dir); err == nil {
			fmt.Fprintf(os.Stderr, "alog: started tracking %s\n", eng.Store.Root)
		}
	}
	if err != nil {
		return err
	}
	configure(eng)
	name := *agent
	if name == "" {
		name = filepath.Base(command[0])
	}
	session := "run-" + time.Now().Format("20060102-150405") + "-" + randomHex(3)

	var mu sync.Mutex // the poller and the exit path both send events
	send := func(kind event.Kind, payload any) {
		mu.Lock()
		defer mu.Unlock()
		raw, _ := json.Marshal(payload)
		if err := eng.Handle(event.Event{Agent: name, Session: session, Kind: kind, Payload: raw}); err != nil {
			eng.LogError(err)
		}
	}

	send(event.SessionStart, map[string]any{"command": command, "mode": "alog run"})
	send(event.TurnStart, event.PromptPayload{})
	fmt.Fprintf(os.Stderr, "alog: recording %s as session %s (turns end after %s without file changes)\n", name, session, *quiet)

	cmd := exec.Command(command[0], command[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "ALOG_SESSION="+session, "ALOG_AGENT="+name, "ALOG_DIR="+eng.Store.Root)
	// Ctrl-C reaches the agent directly (same terminal); alog stays alive to
	// record the last turn after the agent exits.
	signal.Ignore(os.Interrupt)
	if err := cmd.Start(); err != nil {
		send(event.TurnEnd, event.TurnEndPayload{SkipIfUnchanged: true})
		return err
	}

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		watchTurns(eng, *poll, *quiet, done, func() {
			send(event.TurnEnd, event.TurnEndPayload{SkipIfUnchanged: true})
			send(event.TurnStart, event.PromptPayload{})
		})
	}()

	waitErr := cmd.Wait()
	close(done)
	wg.Wait()
	send(event.TurnEnd, event.TurnEndPayload{SkipIfUnchanged: true})

	var exit *exec.ExitError
	if errors.As(waitErr, &exit) {
		os.Exit(exit.ExitCode())
	}
	return waitErr
}

// watchTurns polls the work tree. After changes, once it has been quiet for
// the quiet period, it calls boundary to close the turn and open the next.
func watchTurns(eng *engine.Engine, poll, quiet time.Duration, done <-chan struct{}, boundary func()) {
	last, _ := eng.Repo.Fingerprint()
	var lastChange time.Time
	active := false
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case now := <-t.C:
			fp, err := eng.Repo.Fingerprint()
			if err != nil {
				eng.LogError(err)
				continue
			}
			if fp != last {
				last, lastChange, active = fp, now, true
				continue
			}
			if active && now.Sub(lastChange) >= quiet {
				boundary()
				active = false
				last, _ = eng.Repo.Fingerprint() // the snapshot made the tree clean again
			}
		}
	}
}

// configure applies the project's settings to an engine that will handle
// agent events: step snapshots, and background decision extraction when a
// turn ends. A broken config file is logged and the defaults are used.
func configure(eng *engine.Engine) {
	cfg, err := config.Load(eng.Store.Dir())
	if err != nil {
		eng.LogError(err)
	}
	eng.StepSnapshots = cfg.Snapshot == config.SnapshotStep
	// Manual mode keeps code snapshots but distills no decisions from turns.
	if home, err := brain.Home(); err == nil && homeMode(home) == config.ModeManual {
		eng.OnTurnEnd = nil
		return
	}
	eng.OnTurnEnd = func(hash string, _ record.Note) { startExtract(eng, hash) }
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
