// read_test.go: общие примитивы лимитов, обрезки и подсчёта строк скрипта.
package shared

import (
	"strings"
	"testing"
	"time"
)

func TestCapBytesAndStringKeepUTF8Boundary(t *testing.T) {
	got, truncated := CapBytes([]byte("привет"), 3, false)
	if string(got) != "п" || !truncated {
		t.Fatalf("CapBytes(3) = %q,%v", got, truncated)
	}
	got, truncated = CapBytes([]byte("привет"), 4, false)
	if string(got) != "пр" || !truncated {
		t.Fatalf("CapBytes(4) = %q,%v", got, truncated)
	}
	if s, cut := CapString("abc", 5, false); s != "abc" || cut {
		t.Fatalf("CapString short = %q,%v", s, cut)
	}
	if s, cut := CapString("abcdef", 4, true); s != "abcd" || !cut {
		t.Fatalf("CapString long = %q,%v", s, cut)
	}
}

func TestTimeoutValidationAndOverflow(t *testing.T) {
	zero := 0
	if _, err := PositiveTimeout(&zero); err == nil {
		t.Fatal("zero timeout accepted")
	}
	huge := int(^uint(0) >> 1)
	if _, err := PositiveTimeout(&huge); err == nil {
		t.Fatal("overflowing timeout accepted")
	}
	ms := 500
	got, err := ResolveTimeout(&ms, time.Second, 2*time.Second)
	if err != nil || got != 500*time.Millisecond {
		t.Fatalf("resolved = %v err=%v", got, err)
	}
	over := 3000
	if _, err := ResolveTimeout(&over, time.Second, 2*time.Second); err == nil ||
		!strings.Contains(err.Error(), "maximum") {
		t.Fatalf("over max error = %v", err)
	}
	got, err = ResolveTimeout(nil, time.Second, 2*time.Second)
	if err != nil || got != time.Second {
		t.Fatalf("default = %v err=%v", got, err)
	}
}

func TestScriptLineCount(t *testing.T) {
	for _, tc := range []struct {
		script string
		want   int
	}{
		{"", 0}, {"one", 1}, {"one\n", 1}, {"a\nb", 2}, {"a\nb\n", 2},
	} {
		if got := ScriptLineCount(tc.script); got != tc.want {
			t.Fatalf("ScriptLineCount(%q) = %d, want %d", tc.script, got, tc.want)
		}
	}
}
