package sequencer

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
	"time"
)

// Events written to the journal.
const (
	EventRunStart  = "run_start"
	EventRunResume = "run_resume"
	EventNode      = "node"
	EventNote      = "note"
	EventCut       = "cut"
	EventRunEnd    = "run_end"
)

// Outcome of a node step, an outlet cut or a whole run.
type Outcome string

// Outcomes. Blocked means a dependency did not come up. Skipped means the
// target was already in the wanted state.
const (
	Started Outcome = "started"
	Done    Outcome = "done"
	Skipped Outcome = "skipped"
	Failed  Outcome = "failed"
	Blocked Outcome = "blocked"
)

// Record is one line of the journal and one event of a run.
type Record struct {
	Time    time.Time `json:"time"`
	Run     string    `json:"run"`
	Event   string    `json:"event"`
	Reason  string    `json:"reason,omitempty"`
	Plan    *Plan     `json:"plan,omitempty"`
	Node    string    `json:"node,omitempty"`
	Group   string    `json:"group,omitempty"`
	Outcome Outcome   `json:"outcome,omitempty"`
	Method  string    `json:"method,omitempty"`
	Error   string    `json:"error,omitempty"`
	Message string    `json:"message,omitempty"`
}

// Unfinished is a run that started and never ended. Nodes and Cut hold the
// last outcome recorded for each node and power group.
type Unfinished struct {
	Run    string
	Reason string
	Plan   Plan
	Nodes  map[string]Record
	Cut    map[string]Record
}

// Journal is an append-only file of records, synced to disk on every write
// so that a run can be resumed after a power loss.
type Journal struct {
	mu      sync.Mutex
	file    *os.File
	records []Record
}

// OpenJournal opens or creates the journal at path. A torn last line, left
// by a power loss in the middle of a write, is dropped.
func OpenJournal(path string) (*Journal, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	j := &Journal{file: f}
	good, err := j.load()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := f.Truncate(good); err != nil {
		_ = f.Close()
		return nil, err
	}
	if _, err := f.Seek(good, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, err
	}
	return j, nil
}

func (j *Journal) load() (int64, error) {
	r := bufio.NewReader(j.file)
	var good int64
	for {
		line, err := r.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return good, nil
		}
		if err != nil {
			return 0, err
		}
		var rec Record
		if json.Unmarshal(bytes.TrimSpace(line), &rec) != nil {
			return good, nil
		}
		j.records = append(j.records, rec)
		good += int64(len(line))
	}
}

// Append writes a record and syncs it to disk.
func (j *Journal) Append(rec Record) error {
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, err := j.file.Write(append(line, '\n')); err != nil {
		return err
	}
	if err := j.file.Sync(); err != nil {
		return err
	}
	j.records = append(j.records, rec)
	return nil
}

// Records returns everything in the journal, oldest first.
func (j *Journal) Records() []Record {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]Record(nil), j.records...)
}

// Unfinished returns the latest run if it has no end record.
func (j *Journal) Unfinished() (Unfinished, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	start := -1
	for i := len(j.records) - 1; i >= 0; i-- {
		if j.records[i].Event == EventRunStart {
			start = i
			break
		}
	}
	if start < 0 || j.records[start].Plan == nil {
		return Unfinished{}, false
	}
	u := Unfinished{
		Run:    j.records[start].Run,
		Reason: j.records[start].Reason,
		Plan:   *j.records[start].Plan,
		Nodes:  map[string]Record{},
		Cut:    map[string]Record{},
	}
	for _, rec := range j.records[start+1:] {
		if rec.Run != u.Run {
			continue
		}
		switch rec.Event {
		case EventRunEnd:
			return Unfinished{}, false
		case EventNode:
			u.Nodes[rec.Node] = rec
		case EventCut:
			u.Cut[rec.Group] = rec
		}
	}
	return u, true
}

// Close closes the file.
func (j *Journal) Close() error {
	return j.file.Close()
}
