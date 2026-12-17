// tasks_test.go: тесты сохранения, замены и сортировки задач в файловом хранилище.
package store

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

func TestTaskStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st, err := NewTaskStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	task := domain.Task{
		ID:      domain.TaskID("7"),
		Text:    "check nginx",
		State:   domain.StateExecuting,
		Message: "executing",
		Draft: &domain.Draft{
			Title:    "restart",
			Actions:  []domain.Action{{Index: 1, Kind: domain.ActionKindCommand, Repeat: 1}},
			AddCalls: 2,
		},
		Plan: &domain.Plan{
			ID:       "7-1",
			Task:     domain.TaskID("7"),
			Summary:  "restart nginx",
			Risk:     domain.RiskMedium,
			Actions:  []domain.Action{{Index: 1, Kind: domain.ActionKindCommand, Repeat: 1}},
			PlanHash: "abcdef",
		},
		PlansCount:  1,
		Pool:        domain.ApprovedPool{{PlanID: "7-1", Index: 1, Repeat: 2}},
		Decision:    &domain.Decision{PlanID: "7-1", PlanHash: "abcdef", Decision: domain.DecisionApprove, Note: "ok"},
		Verdict:     &domain.Verdict{Round: 1, OK: false, Checks: []domain.Check{{Name: "unit", Expected: "active", Actual: "failed", Pass: false}}, Remarks: "down"},
		VerifyRound: 1,
	}
	if err := st.Save(task); err != nil {
		t.Fatal(err)
	}

	restarted, err := NewTaskStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := restarted.Get(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, task) {
		t.Fatalf("got %#v, want %#v", got, task)
	}
}

func TestTaskStoreReplacesAtomically(t *testing.T) {
	dir := t.TempDir()
	st, err := NewTaskStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save(domain.Task{ID: "1", Text: "first"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Save(domain.Task{ID: "1", Text: "second", State: domain.StateDone}); err != nil {
		t.Fatal(err)
	}
	got, err := st.Get("1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "second" || got.State != domain.StateDone {
		t.Fatalf("got %+v", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "1.json" {
		t.Fatalf("unexpected entries: %v", entries)
	}
}

func TestTaskStoreListNumericOrder(t *testing.T) {
	dir := t.TempDir()
	st, err := NewTaskStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []domain.TaskID{"10", "2", "1"} {
		if err := st.Save(domain.Task{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".task-leftover"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	tasks, err := st.List()
	if err != nil {
		t.Fatal(err)
	}
	got := make([]domain.TaskID, len(tasks))
	for i, task := range tasks {
		got[i] = task.ID
	}
	want := []domain.TaskID{"1", "2", "10"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func TestTaskStoreListMissingDir(t *testing.T) {
	st, err := NewTaskStore(filepath.Join(t.TempDir(), "missing"))
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := st.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 0 {
		t.Fatalf("got %d tasks, want 0", len(tasks))
	}
}

func TestTaskStoreGetMissing(t *testing.T) {
	st, err := NewTaskStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Get("42"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want os.ErrNotExist", err)
	}
}

func TestTaskStoreRejectInvalidID(t *testing.T) {
	st, err := NewTaskStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save(domain.Task{ID: "../7"}); err == nil {
		t.Fatal("expected Save error")
	}
	if _, err := st.Get("../7"); err == nil {
		t.Fatal("expected Get error")
	}
}

func TestTaskStoreConcurrentSave(t *testing.T) {
	st, err := NewTaskStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const n = 16
	var wg sync.WaitGroup
	for i := 1; i <= n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := domain.TaskID(strconv.Itoa(i))
			if err := st.Save(domain.Task{ID: id}); err != nil {
				t.Errorf("save %s: %v", id, err)
			}
		}(i)
	}
	wg.Wait()
	tasks, err := st.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != n {
		t.Fatalf("got %d tasks, want %d", len(tasks), n)
	}
}
