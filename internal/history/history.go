// Package history answers questions about recorded snapshots: which turn a
// reference means, what happened in it, and which turn wrote a given line.
package history

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"alog/internal/engine"
	"alog/internal/event"
	"alog/internal/record"
	"alog/internal/shadow"
	"alog/internal/store"
)

// Turn is one snapshot with everything known about it.
type Turn struct {
	Entry shadow.Entry `json:"snapshot"`
	Note  record.Note  `json:"record"`
	Steps []Step       `json:"steps,omitempty"`
}

// Step is one tool call made during a turn.
type Step struct {
	N      int       `json:"step"`
	Tool   string    `json:"tool"`
	Detail string    `json:"detail,omitempty"` // file, command or query the tool acted on
	Error  string    `json:"error,omitempty"`
	At     time.Time `json:"at"`
	// Snapshot is the step's own snapshot, when step snapshots are on and the
	// step changed files.
	Snapshot string `json:"snapshot,omitempty"`
}

// ErrNoTurns means nothing has been recorded yet.
var ErrNoTurns = errors.New("no agent turns recorded yet")

// Resolve finds the snapshot ref points to:
//
//	""            the latest agent turn
//	"7"           turn 7 of the most recent session
//	"a1b2:7"      turn 7 of the session whose id starts with "a1b2"
//	"3f2a1b9"     a snapshot hash (any kind: turn, gap or baseline)
//	"7.3", "a1b2:7.3"  step 3 of that turn (needs "snapshot": "step")
func Resolve(repo shadow.Repo, ref string) (shadow.Entry, record.Note, error) {
	ref = strings.TrimSpace(ref)
	if turnRef, stepNum, ok := splitStep(ref); ok {
		_, n, err := Resolve(repo, turnRef)
		if err != nil {
			return shadow.Entry{}, record.Note{}, err
		}
		hash, ok := n.StepSnapshots[stepNum]
		if !ok {
			if len(n.StepSnapshots) == 0 {
				return shadow.Entry{}, record.Note{}, fmt.Errorf("turn %s has no step snapshots (set \"snapshot\": \"step\" in .alog/config.json)", turnRef)
			}
			return shadow.Entry{}, record.Note{}, fmt.Errorf("step %d of turn %s changed no files, so it has no snapshot (steps with one: %s)", stepNum, turnRef, stepList(n.StepSnapshots))
		}
		e, err := repo.Entry(hash)
		if err != nil {
			return shadow.Entry{}, record.Note{}, err
		}
		return e, record.Parse(e.Note), nil
	}
	if strings.HasPrefix(ref, "-") {
		return shadow.Entry{}, record.Note{}, fmt.Errorf("invalid reference %q", ref)
	}

	if ref == "" || isDigits(ref) || strings.Contains(ref, ":") {
		entries, err := repo.Log(0)
		if err != nil {
			return shadow.Entry{}, record.Note{}, err
		}
		latest := -1
		for i, e := range entries {
			if record.Parse(e.Note).Kind == record.Turn {
				latest = i
				break
			}
		}

		switch {
		case ref == "":
			if latest < 0 {
				return shadow.Entry{}, record.Note{}, ErrNoTurns
			}
			return entries[latest], record.Parse(entries[latest].Note), nil

		case strings.Contains(ref, ":"):
			i := strings.LastIndex(ref, ":")
			prefix, num := ref[:i], ref[i+1:]
			n, err := strconv.Atoi(num)
			if err != nil || prefix == "" {
				return shadow.Entry{}, record.Note{}, fmt.Errorf("invalid reference %q (want <session>:<turn>)", ref)
			}
			return findTurn(entries, n, func(s string) bool { return strings.HasPrefix(s, prefix) }, ref)

		default: // digits: a turn number in the latest session
			if latest >= 0 {
				n, _ := strconv.Atoi(ref)
				session := record.Parse(entries[latest].Note).Session
				e, note, err := findTurn(entries, n, func(s string) bool { return s == session }, ref)
				if err == nil || len(ref) < 4 {
					return e, note, err
				}
			} else if len(ref) < 4 {
				return shadow.Entry{}, record.Note{}, ErrNoTurns
			}
			// Long digit strings may also be a hash prefix; fall through.
		}
	}

	hash, err := repo.ResolveCommit(ref)
	if err != nil {
		return shadow.Entry{}, record.Note{}, err
	}
	e, err := repo.Entry(hash)
	if err != nil {
		return shadow.Entry{}, record.Note{}, err
	}
	return e, record.Parse(e.Note), nil
}

// splitStep splits "7.3" or "a1b2:7.3" into the turn ref and the step.
func splitStep(ref string) (string, int, bool) {
	i := strings.LastIndex(ref, ".")
	if i < 0 {
		return "", 0, false
	}
	turn, step := ref[:i], ref[i+1:]
	num := turn
	if j := strings.LastIndex(turn, ":"); j >= 0 {
		num = turn[j+1:]
	}
	if !isDigits(num) || !isDigits(step) {
		return "", 0, false
	}
	n, _ := strconv.Atoi(step)
	return turn, n, true
}

func stepList(m map[int]string) string {
	nums := make([]int, 0, len(m))
	for n := range m {
		nums = append(nums, n)
	}
	sort.Ints(nums)
	parts := make([]string, len(nums))
	for i, n := range nums {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ", ")
}

func findTurn(entries []shadow.Entry, turn int, sessionMatch func(string) bool, ref string) (shadow.Entry, record.Note, error) {
	var found []int
	sessions := map[string]bool{}
	for i, e := range entries {
		n := record.Parse(e.Note)
		if n.Kind == record.Turn && n.Turn == turn && sessionMatch(n.Session) {
			found = append(found, i)
			sessions[n.Session] = true
		}
	}
	switch {
	case len(found) == 0:
		return shadow.Entry{}, record.Note{}, fmt.Errorf("no turn matches %q", ref)
	case len(sessions) > 1:
		ids := make([]string, 0, len(sessions))
		for s := range sessions {
			ids = append(ids, s)
		}
		sort.Strings(ids)
		return shadow.Entry{}, record.Note{}, fmt.Errorf("%q matches turns in several sessions (%s): use more of the session id", ref, strings.Join(ids, ", "))
	}
	e := entries[found[0]]
	return e, record.Parse(e.Note), nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// Load gathers a snapshot's full details, including the turn's tool steps.
func Load(st store.Store, e shadow.Entry, n record.Note) (Turn, error) {
	t := Turn{Entry: e, Note: n}
	if n.Kind != record.Turn {
		return t, nil
	}
	steps, err := Steps(st, n.Session, n.Turn)
	for i := range steps {
		steps[i].Snapshot = n.StepSnapshots[steps[i].N]
	}
	t.Steps = steps
	return t, err
}

// Steps rebuilds a turn's tool calls, in order, from the session's event log.
func Steps(st store.Store, session string, turn int) ([]Step, error) {
	events, err := st.ReadEvents(session)
	if err != nil {
		return nil, err
	}
	var steps []Step
	index := map[int]int{} // step number -> position in steps
	for _, ev := range events {
		if ev.Turn != turn {
			continue
		}
		var tp event.ToolPayload
		switch ev.Kind {
		case event.ToolCall:
			_ = json.Unmarshal(ev.Payload, &tp)
			index[ev.Step] = len(steps)
			steps = append(steps, Step{N: ev.Step, Tool: tp.Name, Detail: describe(tp.Input, st.Root), At: ev.TS})
		case event.ToolResult:
			_ = json.Unmarshal(ev.Payload, &tp)
			if i, ok := index[ev.Step]; ok && tp.Error != "" {
				steps[i].Error = engine.FirstLine(tp.Error)
			}
		}
	}
	return steps, nil
}

// detailKeys are the tool-input fields that best say what a call acted on.
var detailKeys = []string{"file_path", "notebook_path", "path", "command", "pattern", "url", "query", "description", "prompt"}

// describe picks a short human label for a tool's input.
func describe(input json.RawMessage, root string) string {
	var m map[string]any
	if json.Unmarshal(input, &m) != nil {
		return ""
	}
	if m["truncated"] == true {
		return "(large input)"
	}
	pick := func(s string) string {
		s = engine.FirstLine(s)
		if root != "" && filepath.IsAbs(s) {
			if rel, err := filepath.Rel(root, s); err == nil && !strings.HasPrefix(rel, "..") {
				s = rel
			}
		}
		return engine.Truncate(s, 90)
	}
	for _, k := range detailKeys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return pick(s)
		}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return pick(s)
		}
	}
	return ""
}

// Origin is a group of lines last changed by the same snapshot.
type Origin struct {
	Entry       shadow.Entry       `json:"snapshot"`
	Note        record.Note        `json:"record"`
	Lines       []shadow.BlameLine `json:"lines"`
	Uncommitted bool               `json:"uncommitted"` // changed after the last snapshot
}

// Why attributes lines start..end of path (relative to the project root) to
// the snapshots that last changed them, grouped in order of first appearance.
// start <= 0 means the whole file.
func Why(repo shadow.Repo, path string, start, end int) ([]Origin, error) {
	return WhyContents(repo, path, start, end, nil)
}

// WhyContents is Why for the given text of the file (an editor's unsaved
// buffer); nil means the file on disk.
func WhyContents(repo shadow.Repo, path string, start, end int, contents io.Reader) ([]Origin, error) {
	lines, err := repo.BlameContents(path, start, end, contents)
	if err != nil {
		return nil, err
	}
	var origins []Origin
	index := map[string]int{}
	for _, l := range lines {
		key := l.Hash
		if l.Uncommitted() {
			key = "uncommitted"
		}
		i, ok := index[key]
		if !ok {
			o := Origin{Uncommitted: l.Uncommitted()}
			if !o.Uncommitted {
				e, err := repo.Entry(l.Hash)
				if err != nil {
					return nil, err
				}
				o.Entry, o.Note = e, record.Parse(e.Note)
			}
			i = len(origins)
			index[key] = i
			origins = append(origins, o)
		}
		origins[i].Lines = append(origins[i].Lines, l)
	}
	return origins, nil
}

// RelevantDecisions returns the decisions that name path in their files, or all
// of them when none do.
func RelevantDecisions(n record.Note, path string) []event.DecisionPayload {
	var hits []event.DecisionPayload
	for _, d := range n.Decisions {
		for _, f := range d.Files {
			f = filepath.ToSlash(f)
			if f == path || strings.HasSuffix(f, "/"+path) || strings.HasSuffix(path, "/"+f) {
				hits = append(hits, d)
				break
			}
		}
	}
	if len(hits) == 0 {
		return n.Decisions
	}
	return hits
}

// ProjectPath turns a user-supplied path (relative to cwd or absolute) into a
// slash-separated path relative to the project root.
func ProjectPath(root, p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	// Compare real paths so /tmp vs /private/tmp style symlinks don't matter.
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot = root
	}
	if dir, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		abs = filepath.Join(dir, filepath.Base(abs))
	}
	rel, err := filepath.Rel(realRoot, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s is outside the project (%s)", p, root)
	}
	return filepath.ToSlash(rel), nil
}

// ParseFileSpec splits "path", "path:12" or "path:10-20" into its parts.
// start is 0 when no line was given.
func ParseFileSpec(spec string) (path string, start, end int, err error) {
	i := strings.LastIndex(spec, ":")
	if i < 0 {
		return spec, 0, 0, nil
	}
	path, lines := spec[:i], spec[i+1:]
	a, b, ranged := strings.Cut(lines, "-")
	if !isDigits(a) || (ranged && !isDigits(b)) {
		return spec, 0, 0, nil // a ':' that's part of the file name
	}
	start, _ = strconv.Atoi(a)
	end = start
	if ranged {
		end, _ = strconv.Atoi(b)
	}
	if start < 1 || end < start {
		return "", 0, 0, fmt.Errorf("invalid line range %q", lines)
	}
	return path, start, end, nil
}
