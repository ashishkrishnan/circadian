package sequencer

import (
	"os"
	"path/filepath"
	"testing"
)

func openJournal(t *testing.T, path string) *Journal {
	t.Helper()
	j, err := OpenJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Close() })
	return j
}

func appendAll(t *testing.T, j *Journal, recs ...Record) {
	t.Helper()
	for _, rec := range recs {
		if err := j.Append(rec); err != nil {
			t.Fatal(err)
		}
	}
}

func TestJournalSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	plan := Plan{Kind: Shutdown, Tiers: [][]string{{"app"}, {"nas"}}, CutGroups: []string{"ups"}}
	j := openJournal(t, path)
	appendAll(t, j,
		Record{Run: "r1", Event: EventRunStart, Reason: "test", Plan: &plan},
		Record{Run: "r1", Event: EventNode, Node: "app", Outcome: Started},
		Record{Run: "r1", Event: EventNode, Node: "app", Outcome: Done, Method: "sshdocker"},
		Record{Run: "r1", Event: EventNode, Node: "nas", Outcome: Started},
	)
	_ = j.Close()

	j = openJournal(t, path)
	if got := len(j.Records()); got != 4 {
		t.Fatalf("records = %d, want 4", got)
	}
	u, ok := j.Unfinished()
	if !ok {
		t.Fatal("run should be unfinished")
	}
	if u.Run != "r1" || u.Reason != "test" || len(u.Plan.Tiers) != 2 {
		t.Errorf("unfinished = %+v", u)
	}
	if u.Nodes["app"].Outcome != Done || u.Nodes["app"].Method != "sshdocker" || u.Nodes["nas"].Outcome != Started {
		t.Errorf("nodes = %+v", u.Nodes)
	}
}

func TestJournalFinishedRunIsNotUnfinished(t *testing.T) {
	j := openJournal(t, filepath.Join(t.TempDir(), "journal.jsonl"))
	if _, ok := j.Unfinished(); ok {
		t.Error("an empty journal has nothing unfinished")
	}
	plan := Plan{Kind: Restore, Tiers: [][]string{{"nas"}}}
	appendAll(t, j,
		Record{Run: "r1", Event: EventRunStart, Plan: &plan},
		Record{Run: "r1", Event: EventRunEnd, Outcome: Done},
	)
	if _, ok := j.Unfinished(); ok {
		t.Error("an ended run is not unfinished")
	}
	appendAll(t, j, Record{Run: "r2", Event: EventRunStart, Plan: &plan})
	if u, ok := j.Unfinished(); !ok || u.Run != "r2" {
		t.Errorf("unfinished = %+v, %v", u, ok)
	}
}

func TestJournalDropsATornLastLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	plan := Plan{Kind: Shutdown, Tiers: [][]string{{"app"}}}
	j := openJournal(t, path)
	appendAll(t, j, Record{Run: "r1", Event: EventRunStart, Plan: &plan})
	_ = j.Close()

	for _, torn := range []string{`{"run":"r1","event":"no`, "not json\n"} {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(torn); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()

		j = openJournal(t, path)
		if got := len(j.Records()); got != 1 {
			t.Fatalf("after %q: records = %d, want 1", torn, got)
		}
		appendAll(t, j, Record{Run: "r1", Event: EventRunEnd, Outcome: Done})
		_ = j.Close()

		j = openJournal(t, path)
		if got := len(j.Records()); got != 2 {
			t.Fatalf("after %q and an append: records = %d, want 2", torn, got)
		}
		_ = j.Close()
		if err := os.Truncate(path, 0); err != nil {
			t.Fatal(err)
		}
		j = openJournal(t, path)
		appendAll(t, j, Record{Run: "r1", Event: EventRunStart, Plan: &plan})
		_ = j.Close()
	}
}
