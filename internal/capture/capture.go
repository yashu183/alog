// Package capture saves agent sessions that run outside an alog project into
// the user's memory graph, so no conversation is lost for want of `alog init`.
//
// The hook only queues each finished turn, so the agent never waits. A
// background worker (Work) then turns each queued turn into memory, oldest
// first: the local model distills it into a checkpoint with a meaningful
// heading and a short summary, plus one decision node per topic ("Config
// format: TOML"), each saying who made it (the person or the agent), why, and
// what was turned down. Nothing of the reply is copied.
//
// Each session becomes one graph in a space under ~/.alog/spaces, named after
// the session's folder ("Claude Code" for a session started with no folder).
// A session holds a chat key like any other chat, so once the user continues
// the graph from another node (or forgets it), the session stops saving.
package capture

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"alog/internal/brain"
	"alog/internal/event"
	"alog/internal/store"
)

// MinReply is how long (in characters) a reply must be before a session gets
// a graph. Quick questions and one-word answers stay out of the memory graph.
const MinReply = 400

// ScratchSpace holds sessions started with no folder.
const ScratchSpace = "Claude Code"

const maxTitle = 72

// Turn is a finished turn waiting to be turned into memory.
type Turn struct {
	Prompt     string    `json:"prompt"`
	Reply      string    `json:"reply"`
	Transcript string    `json:"transcript,omitempty"`
	Start      time.Time `json:"start"`
	End        time.Time `json:"end"`
}

// state is what capture remembers about one session between hooks.
type state struct {
	Agent    string    `json:"agent"`
	Cwd      string    `json:"cwd,omitempty"`
	Space    string    `json:"space,omitempty"` // space directory
	Graph    string    `json:"graph,omitempty"`
	Key      string    `json:"key,omitempty"`
	Prompt   string    `json:"prompt,omitempty"` // the prompt of the turn in progress
	PromptAt time.Time `json:"prompt_at,omitzero"`
	Queue    []Turn    `json:"queue,omitempty"`
	Off      bool      `json:"off,omitempty"` // stopped saving: behind, or its graph was forgotten
}

// Session names one captured session.
type Session struct{ Agent, ID string }

// Handle records one hook event of a session that isn't in an alog project.
// It reports whether a turn was queued, so the caller can start Work.
func Handle(home string, ev event.Event) (queued bool, err error) {
	sess := Session{ev.Agent, ev.Session}
	switch ev.Kind {
	case event.Prompt:
		var p event.PromptPayload
		_ = json.Unmarshal(ev.Payload, &p)
		text := CleanPrompt(p.Text)
		if skipPrompt(text) {
			return false, nil
		}
		return false, update(home, sess, func(st *state) bool {
			st.Agent, st.Cwd, st.Prompt, st.PromptAt = ev.Agent, ev.Cwd, text, now()
			if st.Key == "" && st.Graph == "" && !st.Off {
				adopt(home, st, text)
			}
			return true
		})
	case event.TurnEnd:
		var p event.TurnEndPayload
		_ = json.Unmarshal(ev.Payload, &p)
		reply := strings.TrimSpace(p.Summary)
		if reply == "" {
			return false, nil // SessionEnd, or a turn with no reply
		}
		err := update(home, sess, func(st *state) bool {
			if st.Off || st.Prompt == "" {
				return false
			}
			st.Queue = append(st.Queue, Turn{Prompt: st.Prompt, Reply: reply, Transcript: p.Transcript, Start: st.PromptAt, End: now()})
			st.Prompt, st.PromptAt = "", time.Time{}
			if ev.Cwd != "" {
				st.Cwd = ev.Cwd
			}
			queued = true
			return true
		})
		return queued, err
	}
	return false, nil
}

// Reading is what a turn's transcript tells capture beyond the prompt and
// reply.
type Reading struct {
	// Saved is true when the agent saved the turn itself with alog's tools
	// (checkpoint, decide or new_graph), so capture doesn't save it twice.
	Saved bool
}

// Reader reads a turn's transcript, if it can.
type Reader func(t Turn) Reading

// Work turns the session's queued turns into memory, oldest first: one
// checkpoint per turn. One worker runs per session at a time; others wait,
// then find the queue empty.
func Work(home string, sess Session, read Reader) error {
	unlock, err := store.LockPath(statePath(home, sess) + ".work")
	if err != nil {
		return err
	}
	defer unlock()
	for {
		var st state
		if err := update(home, sess, func(s *state) bool { st = *s; return false }); err != nil {
			return err
		}
		if st.Off || len(st.Queue) == 0 {
			return update(home, sess, func(s *state) bool {
				if s.Off && len(s.Queue) > 0 {
					s.Queue = nil
					return true
				}
				return false
			})
		}
		t := st.Queue[0]
		off, err := saveTurn(home, &st, t, read)
		if err != nil {
			return err
		}
		if err := update(home, sess, func(s *state) bool {
			if len(s.Queue) > 0 {
				s.Queue = s.Queue[1:]
			}
			s.Space, s.Graph, s.Key = st.Space, st.Graph, st.Key
			s.Off = s.Off || off
			return true
		}); err != nil {
			return err
		}
	}
}

// saveTurn writes one turn as a checkpoint: the prompt as its heading and
// the reply's opening as its summary. It reports whether the session must
// stop saving.
func saveTurn(home string, st *state, t Turn, read Reader) (off bool, err error) {
	if st.Key == "" && utf8.RuneCountInString(t.Reply) < MinReply {
		return false, nil
	}
	if read != nil && read(t).Saved {
		return false, nil // already in the graph: the agent saved it with alog's tools
	}
	var s *brain.Space
	if st.Key != "" {
		s, err = brain.OpenSpace(st.Space)
		if errors.Is(err, brain.ErrNotFound) {
			return true, nil // the space was forgotten
		}
		if err != nil {
			return false, err
		}
	} else if s, err = start(home, st, t.Prompt); err != nil {
		return false, err
	}
	_, err = s.AddAs(st.Graph, st.Key, brain.Node{Kind: brain.Idea, Title: title(t.Prompt), Summary: opening(t.Reply), Source: st.Agent, Surface: brain.EnvSurface()})
	if err != nil {
		return stopped(err)
	}
	return false, nil
}

// stopped sorts a write error: the session is behind or its graph is gone
// (stop saving), or something else went wrong.
func stopped(err error) (bool, error) {
	if errors.Is(err, brain.ErrBehind) || errors.Is(err, brain.ErrNotFound) || errors.Is(err, brain.ErrNoKey) {
		return true, nil
	}
	return false, err
}

// opening is a reply's first paragraph, on one line.
func opening(reply string) string {
	para := strings.TrimSpace(reply)
	if i := strings.Index(para, "\n\n"); i > 0 {
		para = para[:i]
	}
	return oneLine(para, 500)
}

// start makes the session's graph and key.
func start(home string, st *state, prompt string) (*brain.Space, error) {
	name := SpaceName(st.Cwd)
	s, err := brain.FindSpace(home, name)
	if err != nil {
		if s, err = brain.NewSpace(home, name); err != nil {
			return nil, err
		}
	}
	base := title(prompt)
	var g brain.Graph
	for i := 1; ; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s (%d)", base, i)
		}
		g, err = s.NewGraph(name, "")
		if !errors.Is(err, brain.ErrExists) || i > 50 {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	key, err := s.IssueKey(g.ID, "", st.Agent)
	if err != nil {
		return nil, err
	}
	st.Space, st.Graph, st.Key = s.Dir, g.ID, key
	return s, nil
}

// seedKey finds the chat key in an alog seed: "Its chat key is `ak…`".
var seedKey = regexp.MustCompile("(?i)chat key is `(ak[0-9a-z]+)`")

// adopt continues the chat whose seed opens the session: a session started
// from "Explore from here" (or from any alog seed pasted into Claude Code)
// saves on that chat's branch with its key, instead of starting a graph of
// its own. An unknown key is ignored, and the session gets its own graph as
// usual.
func adopt(home string, st *state, prompt string) {
	m := seedKey.FindStringSubmatch(prompt)
	if m == nil {
		return
	}
	s, g, _, err := brain.FindKey(home, m[1])
	if err != nil {
		return
	}
	st.Space, st.Graph, st.Key = s.Dir, g.ID, m[1]
}

// SpaceName is the space a session in folder cwd goes to: the folder's name,
// or ScratchSpace for a session the app started with no folder.
func SpaceName(cwd string) string {
	cwd = filepath.Clean(cwd)
	if cwd == "." || cwd == string(filepath.Separator) || strings.Contains(filepath.ToSlash(cwd), "/scratch-workspaces/") {
		return ScratchSpace
	}
	if home, _ := os.UserHomeDir(); home != "" && cwd == filepath.Clean(home) {
		return ScratchSpace
	}
	return filepath.Base(cwd)
}

var (
	reminder = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)
	pasted   = regexp.MustCompile(`</?pasted_content[^>]*>`)
)

// CleanPrompt drops the <system-reminder> blocks an app adds to the user's
// prompt (Claude Desktop puts one about the session's folder before the first
// prompt) and unwraps pasted text (<pasted_content id=…>), leaving what the
// user typed or pasted.
func CleanPrompt(text string) string {
	return strings.TrimSpace(pasted.ReplaceAllString(reminder.ReplaceAllString(text, ""), ""))
}

// skipPrompt is true for prompts that aren't the user's: notifications from
// background tasks and subagents, and local commands.
func skipPrompt(text string) bool {
	t := strings.TrimSpace(text)
	return t == "" || strings.HasPrefix(t, "<task-notification>") || strings.HasPrefix(t, "<agent-message") ||
		strings.HasPrefix(t, "<command-name>") || strings.HasPrefix(t, "<local-command")
}

func title(prompt string) string {
	if strings.Contains(prompt, "# Context from alog") {
		return "Continued from alog" // a new chat's seed: the context, not a question
	}
	for _, line := range strings.Split(prompt, "\n") {
		if t := strings.Join(strings.Fields(line), " "); t != "" {
			return truncate(t, maxTitle)
		}
	}
	return "Untitled session"
}

func oneLine(s string, n int) string { return truncate(strings.Join(strings.Fields(s), " "), n) }

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

var now = time.Now

var unsafe = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func statePath(home string, sess Session) string {
	name := unsafe.ReplaceAllString(sess.Agent+"-"+sess.ID, "_")
	return filepath.Join(home, "capture", name+".json")
}

// update loads the session's state, lets change edit it, and saves it when
// change returns true, all under the state's lock.
func update(home string, sess Session, change func(*state) bool) error {
	p := statePath(home, sess)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	unlock, err := store.LockPath(p + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	var st state
	b, err := os.ReadFile(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	default:
		_ = json.Unmarshal(b, &st) // a damaged state file starts the session over
	}
	if st.Agent == "" {
		st.Agent = sess.Agent
	}
	if !change(&st) {
		return nil
	}
	b, err = json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// Enqueue adds turns read from elsewhere (a transcript) to a session, as if
// its hooks had seen them. Used to import a past session.
func Enqueue(home string, sess Session, cwd string, turns []Turn) error {
	return update(home, sess, func(st *state) bool {
		st.Cwd = cwd
		for _, t := range turns {
			if t.Prompt = CleanPrompt(t.Prompt); !skipPrompt(t.Prompt) && strings.TrimSpace(t.Reply) != "" {
				st.Queue = append(st.Queue, t)
			}
		}
		return true
	})
}

// ExploreChat is the new chat for an exploration of graph gid: a Claude Code
// session when the graph was captured from Claude Code (the hooks then save
// its turns on the new branch, see adopt), else a Claude Desktop chat. app is
// "code" or "desktop".
func ExploreChat(home string, s *brain.Space, gid string, x brain.Exploration) (seed, link, app string) {
	if captured, _ := s.HasChatFrom(gid, "claude-code"); captured {
		seed = brain.ExploreCodeSeed(x.Pack, x.Key)
		return seed, brain.NewCodeURL(seed, Folder(home, s.Dir, gid)), "code"
	}
	seed = brain.Seed(x.Pack, x.Key)
	return seed, brain.NewChatURL(seed), "desktop"
}

// Folder is the folder a captured session of graph gid worked in, if it
// still exists and isn't a scratch workspace the app made for one session
// (those are removed with it). Empty means none: the new session opens with
// no folder, as the original did.
func Folder(home, spaceDir, gid string) string {
	paths, _ := filepath.Glob(filepath.Join(home, "capture", "*.json"))
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var st state
		if json.Unmarshal(raw, &st) != nil || st.Space != spaceDir || st.Graph != gid || st.Cwd == "" {
			continue
		}
		if SpaceName(st.Cwd) == ScratchSpace {
			continue
		}
		if fi, err := os.Stat(st.Cwd); err == nil && fi.IsDir() {
			return st.Cwd
		}
	}
	return ""
}
