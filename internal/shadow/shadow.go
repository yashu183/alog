// Package shadow wraps a bare git repository that snapshots a project's work tree
// without touching the project's own .git.
package shadow

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// NotesRef is the notes ref that holds each commit's JSON record.
const NotesRef = "alog"

// Author is the identity a snapshot is committed under.
type Author struct {
	Name, Email string
}

// Repo is a shadow repository: GitDir holds history, WorkTree is the project.
type Repo struct {
	GitDir   string
	WorkTree string
}

// Settings applied to every call so the user's global git config can't interfere
// (signing prompts, their own hooks, quoted paths).
var safetyConfig = []string{
	"-c", "commit.gpgsign=false",
	"-c", "core.hooksPath=/dev/null",
	"-c", "core.quotepath=false",
}

// cleanEnv drops inherited GIT_* variables (for example GIT_DIR or GIT_INDEX_FILE
// when an agent runs inside a git hook) so they can't redirect the shadow repo.
func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GIT_") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "GIT_TERMINAL_PROMPT=0")
}

// Init creates the bare repo if it doesn't exist and writes its exclude list.
func Init(gitDir, workTree string, excludes []string) (Repo, error) {
	r := Repo{GitDir: gitDir, WorkTree: workTree}
	if _, err := os.Stat(filepath.Join(gitDir, "HEAD")); err != nil {
		cmd := exec.Command("git", "init", "--bare", "--quiet", "--initial-branch=main", gitDir)
		cmd.Env = cleanEnv()
		if out, err := cmd.CombinedOutput(); err != nil {
			return r, fmt.Errorf("git init: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	exclude := filepath.Join(gitDir, "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil {
		return r, err
	}
	content := "# managed by alog\n" + strings.Join(excludes, "\n") + "\n"
	return r, os.WriteFile(exclude, []byte(content), 0o644)
}

// ProjectHead returns the branch and HEAD commit of the project's own git repo
// (not the shadow repo). Both are empty outside a git repo; head is empty before
// the first commit, branch is empty on a detached HEAD.
func ProjectHead(dir string) (branch, head string) {
	gitOut := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = cleanEnv()
		out, err := cmd.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	return gitOut("symbolic-ref", "--short", "-q", "HEAD"), gitOut("rev-parse", "--verify", "-q", "HEAD")
}

// run executes git against the shadow repo. It returns stdout, the exit code and
// an error for any non-zero exit.
func (r Repo) run(stdin io.Reader, args ...string) (string, int, error) {
	return r.runEnv(nil, stdin, args...)
}

// runEnv is run with extra environment variables.
func (r Repo) runEnv(env []string, stdin io.Reader, args ...string) (string, int, error) {
	full := []string{"--git-dir=" + r.GitDir, "--work-tree=" + r.WorkTree}
	full = append(full, safetyConfig...)
	full = append(full, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = r.WorkTree
	cmd.Env = append(cleanEnv(), env...)
	cmd.Stdin = stdin
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return stdout.String(), exitErr.ExitCode(),
				fmt.Errorf("git %s: %w: %s", firstNonFlag(args), err, strings.TrimSpace(stderr.String()))
		}
		return "", -1, fmt.Errorf("git %s: %w", firstNonFlag(args), err)
	}
	return stdout.String(), 0, nil
}

func firstNonFlag(args []string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == "-c" {
			i++
			continue
		}
		if !strings.HasPrefix(args[i], "-") {
			return args[i]
		}
	}
	return "?"
}

func identity(a Author) []string {
	return []string{"-c", "user.name=" + a.Name, "-c", "user.email=" + a.Email}
}

// HasHead reports whether the repo has at least one commit.
func (r Repo) HasHead() bool {
	_, code, _ := r.run(nil, "rev-parse", "--verify", "--quiet", "HEAD")
	return code == 0
}

// Snapshot stages the whole work tree and commits it. When allowEmpty is false and
// nothing changed, no commit is made and the returned hash is empty.
func (r Repo) Snapshot(msg string, a Author, allowEmpty bool) (hash string, changed bool, err error) {
	if _, _, err := r.run(nil, "add", "--all", "--", "."); err != nil {
		return "", false, err
	}
	changed = true
	if r.HasHead() {
		_, code, err := r.run(nil, "diff", "--cached", "--quiet")
		switch code {
		case 0:
			changed = false
		case 1:
			changed = true
		default:
			return "", false, err
		}
	}
	if !changed && !allowEmpty {
		return "", false, nil
	}
	args := append(identity(a),
		"commit", "--quiet", "--no-verify", "--allow-empty", "--cleanup=verbatim", "-F", "-")
	if _, _, err := r.run(strings.NewReader(msg), args...); err != nil {
		return "", changed, err
	}
	out, _, err := r.run(nil, "rev-parse", "HEAD")
	if err != nil {
		return "", changed, err
	}
	return strings.TrimSpace(out), changed, nil
}

// SetNote attaches (or replaces) the JSON note on a commit.
func (r Repo) SetNote(hash string, data []byte) error {
	args := append(identity(Author{Name: "alog", Email: "alog@alog.local"}),
		"notes", "--ref="+NotesRef, "add", "-f", "-F", "-", hash)
	_, _, err := r.run(bytes.NewReader(data), args...)
	return err
}

// FileStat is one file's line counts in a commit.
type FileStat struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Binary  bool   `json:"binary,omitempty"`
}

// Entry is one commit as read back by Log.
type Entry struct {
	Hash  string     `json:"hash"`
	Date  time.Time  `json:"date"`
	Note  string     `json:"-"` // raw JSON note, empty if none (see record.Parse)
	Files []FileStat `json:"files"`
}

// LogOptions narrow what Log returns.
type LogOptions struct {
	Limit int    // max entries; <= 0 means all
	Rev   string // start from this commit (or range, "a..b") instead of HEAD
	// Hashes lists exact commits to read (no history walk); Rev is then ignored.
	Hashes []string
	Paths  []string // only commits touching these paths (file stats are limited to them too)
}

// Log returns commits newest first. limit <= 0 means all.
func (r Repo) Log(limit int) ([]Entry, error) {
	return r.LogWith(LogOptions{Limit: limit})
}

// Entry returns a single commit.
func (r Repo) Entry(hash string, paths ...string) (Entry, error) {
	entries, err := r.LogWith(LogOptions{Limit: 1, Rev: hash, Paths: paths})
	if err != nil {
		return Entry{}, err
	}
	if len(entries) == 0 {
		return Entry{}, fmt.Errorf("snapshot %s not found", hash)
	}
	return entries[0], nil
}

// ResolveCommit turns a (possibly abbreviated) hash into a full commit hash.
func (r Repo) ResolveCommit(ref string) (string, error) {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return "", fmt.Errorf("invalid snapshot %q", ref)
	}
	out, _, err := r.run(nil, "rev-parse", "--verify", "-q", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("no snapshot matches %q", ref)
	}
	return strings.TrimSpace(out), nil
}

// Patch returns a commit's diff, optionally limited to paths.
func (r Repo) Patch(hash string, color bool, paths ...string) (string, error) {
	c := "--color=never"
	if color {
		c = "--color=always"
	}
	args := append([]string{"show", "--format=", "--patch", "--no-renames", c, hash, "--"}, paths...)
	out, _, err := r.run(nil, args...)
	return out, err
}

// BlameLine says which commit last changed one line of a file.
type BlameLine struct {
	Hash string `json:"hash"` // all zeros when the line changed after the last snapshot
	Line int    `json:"line"`
	Text string `json:"text"`
}

// Uncommitted reports whether the line changed after the last snapshot.
func (b BlameLine) Uncommitted() bool { return strings.Trim(b.Hash, "0") == "" }

// Blame attributes lines start..end (1-based, inclusive) of path, as it is on
// disk now, to snapshot commits. start <= 0 means the whole file.
func (r Repo) Blame(path string, start, end int) ([]BlameLine, error) {
	return r.BlameContents(path, start, end, nil)
}

// BlameContents is Blame with the file's text taken from contents instead of
// the disk (for an editor's unsaved buffer). nil means the file on disk.
func (r Repo) BlameContents(path string, start, end int, contents io.Reader) ([]BlameLine, error) {
	args := []string{"blame", "--line-porcelain"}
	if start > 0 {
		args = append(args, "-L", fmt.Sprintf("%d,%d", start, end))
	}
	if contents != nil {
		args = append(args, "--contents", "-")
	}
	args = append(args, "--", path)
	out, _, err := r.run(contents, args...)
	if err != nil {
		return nil, err
	}
	var lines []BlameLine
	var cur *BlameLine
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "\t") {
			if cur != nil {
				cur.Text = l[1:]
				lines = append(lines, *cur)
				cur = nil
			}
			continue
		}
		f := strings.Fields(l)
		if cur == nil && len(f) >= 3 && (len(f[0]) == 40 || len(f[0]) == 64) && isHex(f[0]) {
			n, _ := strconv.Atoi(f[2])
			cur = &BlameLine{Hash: f[0], Line: n}
		}
	}
	return lines, nil
}

func isHex(s string) bool {
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// LogWith returns commits newest first, filtered by opts.
func (r Repo) LogWith(o LogOptions) ([]Entry, error) {
	args := []string{"log", "--root", "--notes=" + NotesRef, "--numstat", "--no-renames",
		"--format=%x1e%H%x1f%aI%x1f%N%x1f"}
	if o.Limit > 0 {
		args = append(args, "-n"+strconv.Itoa(o.Limit))
	}
	switch {
	case len(o.Hashes) > 0:
		args = append(args, "--no-walk=unsorted")
		for _, h := range o.Hashes {
			if !isHex(h) {
				return nil, fmt.Errorf("invalid hash %q", h)
			}
			args = append(args, h)
		}
	case o.Rev != "":
		if strings.HasPrefix(o.Rev, "-") {
			return nil, fmt.Errorf("invalid revision %q", o.Rev)
		}
		args = append(args, o.Rev)
	}
	args = append(args, "--")
	args = append(args, o.Paths...)
	out, _, err := r.run(nil, args...)
	if err != nil {
		return nil, err
	}
	var entries []Entry
	for _, rec := range strings.Split(out, "\x1e") {
		if strings.TrimSpace(rec) == "" {
			continue
		}
		parts := strings.SplitN(rec, "\x1f", 4)
		if len(parts) < 4 {
			continue
		}
		e := Entry{Hash: parts[0], Note: strings.TrimSpace(parts[2])}
		e.Date, _ = time.Parse(time.RFC3339, parts[1])
		for _, line := range strings.Split(parts[3], "\n") {
			f := strings.SplitN(line, "\t", 3)
			if len(f) != 3 {
				continue
			}
			fs := FileStat{Path: f[2]}
			if f[0] == "-" {
				fs.Binary = true
			} else {
				fs.Added, _ = strconv.Atoi(f[0])
				fs.Deleted, _ = strconv.Atoi(f[1])
			}
			e.Files = append(e.Files, fs)
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// Fingerprint summarises the work tree's changes since the last snapshot: the
// changed paths plus each one's size and modification time. It changes
// whenever a file is edited, so polling it shows when an agent is active.
func (r Repo) Fingerprint() (string, error) {
	out, _, err := r.run(nil, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, entry := range strings.Split(out, "\x00") {
		if len(entry) < 4 {
			continue
		}
		path := entry[3:]
		fmt.Fprintf(h, "%s\x00", entry)
		if fi, err := os.Lstat(filepath.Join(r.WorkTree, path)); err == nil {
			fmt.Fprintf(h, "%d %d\x00", fi.Size(), fi.ModTime().UnixNano())
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Head returns the current snapshot commit.
func (r Repo) Head() (string, error) {
	out, _, err := r.run(nil, "rev-parse", "--verify", "HEAD")
	return strings.TrimSpace(out), err
}

// SnapshotSide stages the work tree and, if its tree differs from parent's,
// commits it with parent as its only parent, without moving HEAD. The commit
// is kept alive by ref. It returns "" when nothing changed.
func (r Repo) SnapshotSide(msg string, a Author, parent, ref string) (string, error) {
	if _, _, err := r.run(nil, "add", "--all", "--", "."); err != nil {
		return "", err
	}
	tree, _, err := r.run(nil, "write-tree")
	if err != nil {
		return "", err
	}
	tree = strings.TrimSpace(tree)
	parentTree, _, err := r.run(nil, "rev-parse", parent+"^{tree}")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(parentTree) == tree {
		return "", nil
	}
	args := append(identity(a), "commit-tree", tree, "-p", parent, "-F", "-")
	out, _, err := r.run(strings.NewReader(msg), args...)
	if err != nil {
		return "", err
	}
	hash := strings.TrimSpace(out)
	if _, _, err := r.run(nil, "update-ref", ref, hash); err != nil {
		return "", err
	}
	return hash, nil
}

// Files lists the paths in a snapshot.
func (r Repo) Files(hash string) ([]string, error) {
	out, _, err := r.run(nil, "ls-tree", "-r", "-z", "--name-only", hash)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(out, "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

// Restore makes the work tree's tracked files match the snapshot hash: files
// it has are written back, files it lacks (but the current snapshot has) are
// deleted. Ignored files are never touched. Take a snapshot first, so the
// current state is saved. It returns the paths written and deleted.
func (r Repo) Restore(hash string) (written, deleted []string, err error) {
	want, err := r.Files(hash)
	if err != nil {
		return nil, nil, err
	}
	have, err := r.Files("HEAD")
	if err != nil {
		return nil, nil, err
	}
	keep := map[string]bool{}
	for _, f := range want {
		keep[f] = true
	}
	for _, f := range have {
		if !keep[f] {
			deleted = append(deleted, f)
		}
	}
	changed, _, err := r.run(nil, "diff", "--name-only", "-z", "--no-renames", "HEAD", hash)
	if err != nil {
		return nil, nil, err
	}
	gone := map[string]bool{}
	for _, f := range deleted {
		gone[f] = true
	}
	for _, f := range strings.Split(changed, "\x00") {
		if f != "" && !gone[f] {
			written = append(written, f)
		}
	}

	if len(want) > 0 {
		if _, _, err := r.run(nil, "checkout", hash, "--", "."); err != nil {
			return nil, nil, err
		}
	}
	for _, f := range deleted {
		p := filepath.Join(r.WorkTree, filepath.FromSlash(f))
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return written, deleted, err
		}
		removeEmptyParents(filepath.Dir(p), r.WorkTree)
	}
	return written, deleted, nil
}

// removeEmptyParents deletes now-empty directories up to (not including) root.
func removeEmptyParents(dir, root string) {
	root = filepath.Clean(root)
	for dir = filepath.Clean(dir); dir != root && strings.HasPrefix(dir, root); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil { // fails when not empty
			return
		}
	}
}

// Export writes the files of snapshot hash into dir, which must exist.
func (r Repo) Export(hash, dir string) error {
	tmp := Repo{GitDir: r.GitDir, WorkTree: dir}
	// A throwaway index, so the shadow repo's own index isn't touched.
	idx, err := os.CreateTemp("", "alog-index-*")
	if err != nil {
		return err
	}
	idx.Close()
	os.Remove(idx.Name())
	defer os.Remove(idx.Name())
	_, _, err = tmp.runEnv([]string{"GIT_INDEX_FILE=" + idx.Name()}, nil, "checkout", hash, "--", ".")
	return err
}

// Dirty reports whether the work tree has changes since the last snapshot.
func (r Repo) Dirty() (bool, error) {
	out, _, err := r.run(nil, "status", "--porcelain", "--untracked-files=all")
	return strings.TrimSpace(out) != "", err
}

// Diff lists the files that differ between two snapshots, with a status
// letter each (A added, M modified, D deleted, going from → to).
func (r Repo) Diff(from, to string) ([][2]string, error) {
	out, _, err := r.run(nil, "diff", "--name-status", "-z", "--no-renames", from, to)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(strings.TrimRight(out, "\x00"), "\x00")
	var res [][2]string
	for i := 0; i+1 < len(parts); i += 2 {
		res = append(res, [2]string{parts[i], parts[i+1]})
	}
	return res, nil
}

// ProjectGit runs git in the project's own repo (not the shadow repo), with
// inherited GIT_* variables removed.
func ProjectGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = cleanEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("git %s: %w: %s", firstNonFlag(args), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// RefHash returns the commit a ref points to, or "" if it doesn't exist.
func (r Repo) RefHash(ref string) string {
	out, _, err := r.run(nil, "rev-parse", "-q", "--verify", ref)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// IsAncestor reports whether commit a is an ancestor of (or equal to) b.
func (r Repo) IsAncestor(a, b string) bool {
	_, code, _ := r.run(nil, "merge-base", "--is-ancestor", a, b)
	return code == 0
}

// NotesChanged lists the commits whose alog note differs between two versions
// of the notes ref.
func (r Repo) NotesChanged(oldRef, newRef string) ([]string, error) {
	out, _, err := r.run(nil, "diff-tree", "-r", "--name-only", "--no-commit-id", oldRef, newRef)
	if err != nil {
		return nil, err
	}
	var hashes []string
	for _, p := range strings.Split(out, "\n") {
		if h := strings.ReplaceAll(strings.TrimSpace(p), "/", ""); isHex(h) && len(h) == 40 {
			hashes = append(hashes, h)
		}
	}
	return hashes, nil
}
