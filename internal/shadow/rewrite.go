package shadow

import (
	"bufio"
	"errors"
	"fmt"
	"strings"
)

// Drop removes commits from the main history for good, for alog's forget.
//
// The main history is a straight line of full snapshots, so a commit can be
// taken out by re-parenting the commits after it: their trees (the files) stay
// exactly the same, only their hashes change. Side refs (step snapshots) based
// on a changed commit are rebased the same way, and the refs in deleteRefs are
// removed. The notes ref is rebuilt as a single commit with no history, so old
// note blobs don't survive, and hashes inside notes (a rewind's target, a
// turn's step snapshots) are updated.
//
// It returns old → new hashes for every kept commit (unchanged ones map to
// themselves). Call Purge afterwards to delete the dropped objects from disk.
func (r Repo) Drop(drop map[string]bool, deleteRefs []string) (map[string]string, error) {
	oldTip, err := r.Head()
	if err != nil {
		return nil, err
	}
	main, err := r.chain(oldTip, "")
	if err != nil {
		return nil, err
	}
	keep := map[string]string{}    // kept commit → its new hash
	nearest := map[string]string{} // dropped commit → new hash of the kept commit before it
	prev, changed := "", false
	for _, c := range main {
		if drop[c.hash] {
			nearest[c.hash] = prev
			changed = true
			continue
		}
		if !changed {
			keep[c.hash], prev = c.hash, c.hash
			continue
		}
		h, err := r.recommit(c.hash, prev, movedReplacer(keep))
		if err != nil {
			return nil, err
		}
		keep[c.hash], prev = h, h
	}
	if prev == "" {
		return nil, errors.New("that would drop every snapshot, the baseline included")
	}
	if len(nearest) == 0 && len(deleteRefs) == 0 {
		return keep, nil
	}
	if prev != oldTip {
		if _, _, err := r.run(nil, "update-ref", "HEAD", prev, oldTip); err != nil {
			return nil, err
		}
	}
	for _, ref := range deleteRefs {
		if r.RefHash(ref) != "" {
			if _, _, err := r.run(nil, "update-ref", "-d", ref); err != nil {
				return nil, err
			}
		}
	}

	// Side refs: rebase each chain whose base changed.
	refs, _, err := r.run(nil, "for-each-ref", "--format=%(refname)", "refs/alog/")
	if err != nil {
		return nil, err
	}
	for _, ref := range strings.Fields(refs) {
		side, err := r.chain(ref, oldTip)
		if err != nil || len(side) == 0 {
			continue
		}
		base := side[0].parent
		newBase, ok := keep[base]
		if !ok {
			newBase = nearest[base]
		}
		if newBase == base {
			for _, c := range side {
				keep[c.hash] = c.hash
			}
			continue
		}
		p := newBase
		for _, c := range side {
			h, err := r.recommit(c.hash, p, nil)
			if err != nil {
				return nil, err
			}
			keep[c.hash], p = h, h
		}
		if _, _, err := r.run(nil, "update-ref", ref, p); err != nil {
			return nil, err
		}
	}
	return keep, r.rewriteNotes(keep)
}

// Purge deletes every object no ref reaches any more, reflogs included.
func (r Repo) Purge() error {
	if _, _, err := r.run(nil, "reflog", "expire", "--expire=now", "--all"); err != nil {
		return err
	}
	_, _, err := r.run(nil, "gc", "--prune=now", "--quiet")
	return err
}

type link struct{ hash, parent string }

// chain lists the commits reachable from tip and not from stop, oldest
// first, each with its parent. It refuses merges: alog's history is linear.
func (r Repo) chain(tip, stop string) ([]link, error) {
	args := []string{"rev-list", "--reverse", "--parents", tip}
	if stop != "" {
		args = append(args, "^"+stop)
	}
	out, _, err := r.run(nil, args...)
	if err != nil {
		return nil, err
	}
	var res []link
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		switch len(f) {
		case 0:
		case 1:
			res = append(res, link{hash: f[0]})
		case 2:
			res = append(res, link{hash: f[0], parent: f[1]})
		default:
			return nil, fmt.Errorf("snapshot %s has %d parents: alog's history should be a straight line", f[0], len(f)-1)
		}
	}
	return res, nil
}

// recommit makes a copy of commit c on top of parent: same tree, authors and
// dates, and the same message with moved hashes updated (a rewind names its
// target).
func (r Repo) recommit(c, parent string, fix *strings.Replacer) (string, error) {
	raw, _, err := r.run(nil, "cat-file", "commit", c)
	if err != nil {
		return "", err
	}
	head, msg, _ := strings.Cut(raw, "\n\n")
	var tree string
	var env []string
	sc := bufio.NewScanner(strings.NewReader(head))
	for sc.Scan() {
		key, val, _ := strings.Cut(sc.Text(), " ")
		switch key {
		case "tree":
			tree = val
		case "author", "committer":
			name, email, date, ok := parseIdent(val)
			if !ok {
				return "", fmt.Errorf("snapshot %s: unreadable %s line", c, key)
			}
			k := strings.ToUpper(key)
			env = append(env, "GIT_"+k+"_NAME="+name, "GIT_"+k+"_EMAIL="+email, "GIT_"+k+"_DATE="+date)
		}
	}
	args := []string{"commit-tree", tree}
	if parent != "" {
		args = append(args, "-p", parent)
	}
	if fix != nil {
		msg = fix.Replace(msg)
	}
	out, _, err := r.runEnv(env, strings.NewReader(msg), append(args, "-F", "-")...)
	return strings.TrimSpace(out), err
}

// parseIdent splits "Name <email> 1700000000 +0000".
func parseIdent(s string) (name, email, date string, ok bool) {
	lt, gt := strings.Index(s, " <"), strings.LastIndex(s, ">")
	if lt < 0 || gt < lt {
		return "", "", "", false
	}
	return s[:lt], s[lt+2 : gt], strings.TrimSpace(s[gt+1:]), true
}

// rewriteNotes rebuilds refs/notes/alog from scratch: one note per kept
// commit, under its new hash, with hashes inside the note updated.
func (r Repo) rewriteNotes(keep map[string]string) error {
	ref := "refs/notes/" + NotesRef
	if r.RefHash(ref) == "" {
		return nil
	}
	out, _, err := r.run(nil, "notes", "--ref="+NotesRef, "list")
	if err != nil {
		return err
	}
	replacer := movedReplacer(keep)
	var tree strings.Builder
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		blob, commit := f[0], f[1]
		to, ok := keep[commit]
		if !ok {
			continue // a dropped commit's note
		}
		if replacer != nil {
			data, _, err := r.run(nil, "cat-file", "blob", blob)
			if err != nil {
				return err
			}
			if updated := replacer.Replace(data); updated != data {
				h, _, err := r.run(strings.NewReader(updated), "hash-object", "-w", "--stdin")
				if err != nil {
					return err
				}
				blob = strings.TrimSpace(h)
			}
		}
		fmt.Fprintf(&tree, "100644 blob %s\t%s\n", blob, to)
	}
	t, _, err := r.run(strings.NewReader(tree.String()), "mktree")
	if err != nil {
		return err
	}
	c, _, err := r.run(strings.NewReader("Notes rewritten by alog forget\n"),
		append(identity(Author{Name: "alog", Email: "alog@alog.local"}), "commit-tree", strings.TrimSpace(t), "-F", "-")...)
	if err != nil {
		return err
	}
	_, _, err = r.run(nil, "update-ref", ref, strings.TrimSpace(c))
	return err
}

// movedReplacer rewrites the hashes in keep that changed, or is nil if none did.
func movedReplacer(keep map[string]string) *strings.Replacer {
	var moved []string
	for o, n := range keep {
		if o != n {
			moved = append(moved, o, n)
		}
	}
	if len(moved) == 0 {
		return nil
	}
	return strings.NewReplacer(moved...)
}
