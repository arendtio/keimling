package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Journal struct {
	mu      sync.Mutex
	File    *os.File
	History []json.RawMessage
	// lastSync is when the file was last flushed to the device; see syncLocked.
	lastSync time.Time
	// syncs counts the fsyncs syncLocked really issued. Only tests read it (to
	// prove the per-interval amortisation without a wall-clock bound); keeping
	// the count changes no behaviour.
	syncs int
	// Branch tags new rows. Empty is the original transcript.
	Branch string
}

func OpenJournal(path string, resume bool) (*Journal, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	var history []json.RawMessage
	var view []json.RawMessage
	if resume {
		rows, err := readJournalRows(path)
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		for _, row := range rows {
			if row.Branch != "" {
				continue
			}
			if row.Type == "item" && len(row.Item) > 0 {
				history = append(history, row.Item)
				view = append(view, row.Item)
			}
			if row.Type == "checkpoint" && len(row.Item) > 0 {
				var snap []json.RawMessage
				if json.Unmarshal(row.Item, &snap) == nil {
					view = snap
				}
			}
		}
	}
	// Reconcile interrupted calls against the compacted model-facing view.
	if resume {
		pending := map[string]bool{}
		for _, raw := range view {
			var x struct {
				Type   string `json:"type"`
				CallID string `json:"call_id"`
			}
			if json.Unmarshal(raw, &x) != nil {
				continue
			}
			if x.Type == "function_call" && x.CallID != "" {
				pending[x.CallID] = true
			}
			if x.Type == "function_call_output" {
				delete(pending, x.CallID)
			}
		}
		for id := range pending {
			output, _ := json.Marshal(map[string]string{"type": "function_call_output", "call_id": id, "output": "INTERRUPTED: execution state unknown. Inspect before retrying."})
			view = append(view, output)
		}
	}
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if !resume {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0600)
	if err != nil {
		return nil, err
	}
	if view == nil {
		view = history
	}
	return &Journal{File: f, History: view}, nil
}
func (j *Journal) AppendItem(item json.RawMessage) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.writeItemLocked(item); err != nil {
		return err
	}
	j.History = append(j.History, item)
	return nil
}

// AppendRow writes a non-item row (turn timings). It stays out of History, so
// the model input and a resume are unaffected.
func (j *Journal) AppendRow(typ string, value any) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	rec := map[string]any{"type": typ, "item": json.RawMessage(b)}
	if j.Branch != "" {
		rec["branch"] = j.Branch
	}
	row, _ := json.Marshal(rec)
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, err := fmt.Fprintln(j.File, string(row)); err != nil {
		return err
	}
	bumpThreadListRevision()
	bumpSessionViewRevision()
	return j.syncLocked()
}

// journalSyncInterval amortizes the fsync of the transcript.
var journalSyncInterval = time.Second

// syncLocked flushes at most once per interval. One fsync per row cost about
// 6 ms, so a wave of 100 parallel reads spent most of a second writing a
// transcript the reader does not need on disk that badly: the reads themselves
// took 2 ms. A machine crash can now lose the last second of the transcript; a
// process crash loses nothing, and checkpoints still sync.
func (j *Journal) syncLocked() error {
	if time.Since(j.lastSync) < journalSyncInterval {
		return nil
	}
	j.lastSync = time.Now()
	j.syncs++
	return j.File.Sync()
}

// AppendItemFileOnly writes the journal line without changing History.
// A running turn keeps the history it already loaded.
func (j *Journal) AppendItemFileOnly(item json.RawMessage) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.writeItemLocked(item)
}

func appendSessionItem(path string, item any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(item)
	if err != nil {
		return err
	}
	row, err := json.Marshal(map[string]any{"type": "item", "item": json.RawMessage(b)})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := fmt.Fprintln(f, string(row)); err != nil {
		return err
	}
	bumpThreadListRevision()
	bumpSessionViewRevision()
	return f.Sync()
}

func (j *Journal) writeItemLocked(item json.RawMessage) error {
	rec := map[string]any{"type": "item", "item": item}
	if j.Branch != "" {
		rec["branch"] = j.Branch
	}
	row, _ := json.Marshal(rec)
	if _, err := fmt.Fprintln(j.File, string(row)); err != nil {
		return err
	}
	bumpThreadListRevision()
	bumpSessionViewRevision()
	return j.syncLocked()
}
func (j *Journal) AppendCheckpoint(history []json.RawMessage, level string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	snapshot, _ := json.Marshal(history)
	rec := map[string]any{"type": "checkpoint", "level": level, "item": json.RawMessage(snapshot)}
	if j.Branch != "" {
		rec["branch"] = j.Branch
	}
	row, _ := json.Marshal(rec)
	if _, err := fmt.Fprintln(j.File, string(row)); err != nil {
		return err
	}
	bumpThreadListRevision()
	bumpSessionViewRevision()
	if err := j.File.Sync(); err != nil {
		return err
	}
	j.History = history
	return nil
}
func (j *Journal) Close() error {
	j.mu.Lock()
	_ = j.File.Sync()
	j.mu.Unlock()
	return j.File.Close()
}

// NewChat preserves the previous journal as a timestamped archive.
func (j *Journal) NewChat() error {
	path := j.File.Name()
	if err := j.File.Close(); err != nil {
		return err
	}
	archive := fmt.Sprintf("%s.%s.bak", path, time.Now().Format("20060102-150405.000000000"))
	if err := os.Rename(path, archive); err != nil {
		return err
	}
	bumpThreadListRevision()
	bumpSessionViewRevision()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	j.File = f
	j.History = nil
	return nil
}
