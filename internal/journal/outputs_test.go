// outputs_test.go: тесты сохранения артефактов вывода, дайджеста, нумерации и схемы команды.
package journal

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

func TestOutputsSaveContentAndPath(t *testing.T) {
	root := t.TempDir()
	outputs, err := NewOutputs(root)
	if err != nil {
		t.Fatal(err)
	}
	out, err := outputs.Save(domain.TaskID("7"), []byte("out\n"), []byte("err\n"))
	if err != nil {
		t.Fatal(err)
	}
	if out.Seq != 1 {
		t.Fatalf("seq = %d, want 1", out.Seq)
	}
	wantPath := filepath.Join(root, "7", "1.out")
	if out.Path != wantPath {
		t.Fatalf("path = %q, want %q", out.Path, wantPath)
	}
	data, err := os.ReadFile(out.Path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "out\n\n--stderr--\nerr\n"; got != want {
		t.Fatalf("file content = %q, want %q", got, want)
	}
	if out.Digest != "out\n\n--stderr--\nerr\n" {
		t.Fatalf("digest = %q", out.Digest)
	}
}

func TestOutputsDigestLimits(t *testing.T) {
	outputs, err := NewOutputs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	var twenty strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&twenty, "line%d\n", i)
	}
	out, err := outputs.Save(domain.TaskID("1"), []byte(twenty.String()), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := out.Digest, twenty.String()+"\n--stderr--\n"; got != want {
		t.Fatalf("20 lines digest = %q, want %q", got, want)
	}

	var twentyOne strings.Builder
	for i := 1; i <= 21; i++ {
		fmt.Fprintf(&twentyOne, "line%d\n", i)
	}
	out, err = outputs.Save(domain.TaskID("1"), []byte(twentyOne.String()), []byte("warn\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := out.Digest, twenty.String()+"…\n--stderr--\nwarn\n"; got != want {
		t.Fatalf("21 lines digest = %q, want %q", got, want)
	}

	long := bytes.Repeat([]byte("x"), digestMaxBytes+100)
	out, err = outputs.Save(domain.TaskID("1"), long, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := string(long[:digestMaxBytes]) + "…\n--stderr--\n"
	if out.Digest != want {
		t.Fatalf("byte-limited digest len = %d, want %d", len(out.Digest), len(want))
	}
}

func TestOutputsSequenceSurvivesRestart(t *testing.T) {
	root := t.TempDir()
	outputs, err := NewOutputs(root)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		out, err := outputs.Save(domain.TaskID("7"), []byte("x"), nil)
		if err != nil {
			t.Fatal(err)
		}
		if out.Seq != i {
			t.Fatalf("seq = %d, want %d", out.Seq, i)
		}
	}

	restarted, err := NewOutputs(root)
	if err != nil {
		t.Fatal(err)
	}
	out, err := restarted.Save(domain.TaskID("7"), []byte("x"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.Seq != 3 {
		t.Fatalf("seq after restart = %d, want 3", out.Seq)
	}
	if _, err := os.Stat(filepath.Join(root, "7", "3.out")); err != nil {
		t.Fatal(err)
	}
}

func TestOutputsConcurrentSave(t *testing.T) {
	outputs, err := NewOutputs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const n = 16
	seqs := make(chan int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := outputs.Save(domain.TaskID("9"), []byte("x"), nil)
			if err != nil {
				t.Errorf("save: %v", err)
				return
			}
			seqs <- out.Seq
		}()
	}
	wg.Wait()
	close(seqs)
	seen := make(map[int]bool, n)
	for seq := range seqs {
		if seen[seq] {
			t.Fatalf("duplicate seq %d", seq)
		}
		seen[seq] = true
	}
	if len(seen) != n {
		t.Fatalf("got %d seqs, want %d", len(seen), n)
	}
}

func TestOutputFitsCommandEvent(t *testing.T) {
	outputs, err := NewOutputs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	out, err := outputs.Save(domain.TaskID("7"), []byte("ok\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	ev := NewCommandEvent(domain.TaskID("7"), ActorOps, "systemctl restart nginx", 0, out.Digest, out.Path)
	if err := ev.Validate(); err != nil {
		t.Fatalf("event invalid: %v", err)
	}
	if ev.Output != out.Digest || ev.OutputFile != out.Path {
		t.Fatalf("event output = %q, output_file = %q", ev.Output, ev.OutputFile)
	}
}

func TestOutputsRejectInvalidTask(t *testing.T) {
	outputs, err := NewOutputs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := outputs.Save(domain.TaskID("../7"), []byte("x"), nil); err == nil {
		t.Fatal("expected error for non-decimal task")
	}
}
