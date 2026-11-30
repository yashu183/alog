// Package index keeps a searchable cache of the shadow repo's history in
// .alog/index.json, so search and the web view don't re-read git every time.
//
// It is only a cache: deleting it is safe, and it is rebuilt from git as
// needed. New snapshots are read incrementally (old HEAD..HEAD), and notes
// changed later (decision extraction amends old turns) are found by diffing
// the notes ref.
package index

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"alog/internal/record"
	"alog/internal/shadow"
)

// FileName is the cache file inside .alog/.
const FileName = "index.json"

// version changes whenever the cached format does, forcing a rebuild.
const version = 1

const notesRef = "refs/notes/" + shadow.NotesRef

// Item is one snapshot on the main history.
type Item struct {
	Hash  string            `json:"hash"`
	Date  time.Time         `json:"date"`
	Files []shadow.FileStat `json:"files"`
	Note  record.Note       `json:"record"`
}

// Index is the cached history, newest first.
type Index struct {
	Version int    `json:"version"`
	Head    string `json:"head"`  // HEAD when last updated
	Notes   string `json:"notes"` // notes ref when last updated
	Items   []Item `json:"items"`
}

// Load returns an up-to-date index for repo, reading and refreshing the cache
// file in dir. A cache that can't be read or written is rebuilt or skipped:
// the result is always correct.
func Load(repo shadow.Repo, dir string) (*Index, error) {
	path := filepath.Join(dir, FileName)
	var idx Index
	if data, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(data, &idx) != nil || idx.Version != version {
			idx = Index{}
		}
	}
	changed, err := idx.refresh(repo)
	if err != nil {
		return nil, err
	}
	if changed {
		_ = save(path, &idx) // a cache we can't write still served this call
	}
	return &idx, nil
}

// refresh brings the index up to date. It reports whether anything changed.
func (idx *Index) refresh(repo shadow.Repo) (bool, error) {
	head := repo.RefHash("HEAD")
	notes := repo.RefHash(notesRef)
	if head == idx.Head && notes == idx.Notes && idx.Version == version {
		return false, nil
	}

	incremental := idx.Version == version && idx.Head != "" && head != "" && repo.IsAncestor(idx.Head, head)
	if !incremental {
		entries, err := repo.Log(0)
		if err != nil {
			return false, err
		}
		*idx = Index{Version: version, Head: head, Notes: notes, Items: items(entries)}
		return true, nil
	}

	fresh := map[string]bool{}
	if head != idx.Head {
		entries, err := repo.LogWith(shadow.LogOptions{Rev: idx.Head + "..HEAD"})
		if err != nil {
			return false, err
		}
		for _, e := range entries {
			fresh[e.Hash] = true
		}
		idx.Items = append(items(entries), idx.Items...)
	}

	if notes != idx.Notes && idx.Notes != "" && notes != "" {
		hashes, err := repo.NotesChanged(idx.Notes, notes)
		if err != nil {
			return false, err
		}
		pos := map[string]int{}
		for i, it := range idx.Items {
			pos[it.Hash] = i
		}
		var stale []string
		for _, h := range hashes {
			if _, ok := pos[h]; ok && !fresh[h] {
				stale = append(stale, h) // step snapshots aren't indexed: skipped here
			}
		}
		if len(stale) > 0 {
			entries, err := repo.LogWith(shadow.LogOptions{Hashes: stale})
			if err != nil {
				return false, err
			}
			for _, it := range items(entries) {
				idx.Items[pos[it.Hash]] = it
			}
		}
	}
	idx.Head, idx.Notes = head, notes
	return true, nil
}

func items(entries []shadow.Entry) []Item {
	out := make([]Item, len(entries))
	for i, e := range entries {
		out[i] = Item{Hash: e.Hash, Date: e.Date, Files: e.Files, Note: record.Parse(e.Note)}
	}
	return out
}

func save(path string, idx *Index) error {
	data, err := json.Marshal(idx)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	return nil
}

// Entry turns an item back into a shadow entry plus its note, for the views.
func (it Item) Entry() shadow.Entry {
	raw, _ := json.Marshal(it.Note)
	return shadow.Entry{Hash: it.Hash, Date: it.Date, Files: it.Files, Note: string(raw)}
}
