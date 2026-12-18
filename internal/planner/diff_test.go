// diff_test.go: тесты unified diff: контекст, несколько хунков, новый файл и отсутствие перевода строки.
package planner

import (
	"strings"
	"testing"
)

func TestUnifiedDiffKeepsThreeContextLines(t *testing.T) {
	oldContent := "l1\nl2\nl3\nl4\nl5\nl6\nl7\n"
	newContent := "l1\nl2\nl3\nl4-changed\nl5\nl6\nl7\n"
	diff := unifiedDiff("/etc/app.conf", []byte(oldContent), []byte(newContent))
	wantLines := []string{
		"--- a/etc/app.conf",
		"+++ b/etc/app.conf",
		"@@ -1,7 +1,7 @@",
		" l1",
		" l2",
		" l3",
		"-l4",
		"+l4-changed",
		" l5",
		" l6",
		" l7",
	}
	gotLines := strings.Split(strings.TrimSuffix(diff, "\n"), "\n")
	if len(gotLines) != len(wantLines) {
		t.Fatalf("diff lines = %q, want %q", gotLines, wantLines)
	}
	for i := range wantLines {
		if gotLines[i] != wantLines[i] {
			t.Fatalf("line %d = %q, want %q (diff %q)", i, gotLines[i], wantLines[i], diff)
		}
	}
}

func TestUnifiedDiffSplitsDistantHunks(t *testing.T) {
	oldContent := "a1\na2\na3\na4\na5\na6\na7\na8\na9\na10\na11\na12\n"
	newContent := "a1\nchanged2\na3\na4\na5\na6\na7\na8\na9\na10\nchanged11\na12\n"
	diff := unifiedDiff("/opt/file", []byte(oldContent), []byte(newContent))
	if got := strings.Count(diff, "@@ -"); got != 2 {
		t.Fatalf("hunks = %d, want 2: %q", got, diff)
	}
	if !strings.Contains(diff, "-a2\n+changed2") || !strings.Contains(diff, "-a11\n+changed11") {
		t.Fatalf("diff missing changes: %q", diff)
	}
	if !strings.Contains(diff, "@@ -1,5 +1,5 @@") {
		t.Fatalf("first hunk header wrong: %q", diff)
	}
	if !strings.Contains(diff, "@@ -8,5 +8,5 @@") {
		t.Fatalf("second hunk header wrong: %q", diff)
	}
}

func TestUnifiedDiffNewFileAndNoTrailingNewline(t *testing.T) {
	newFile := unifiedDiff("/opt/new.conf", nil, []byte("x=1\ny=2\n"))
	if !strings.Contains(newFile, "@@ -0,0 +1,2 @@\n+x=1\n+y=2\n") {
		t.Fatalf("new file diff = %q", newFile)
	}
	noNewline := unifiedDiff("/opt/noeol", []byte("a\n"), []byte("a"))
	if !strings.Contains(noNewline, "-a\n+a\n\\ No newline at end of file\n") {
		t.Fatalf("no-newline diff = %q", noNewline)
	}
	if diff := unifiedDiff("/opt/same", []byte("a\n"), []byte("a\n")); diff != "" {
		t.Fatalf("identical diff = %q", diff)
	}
}
