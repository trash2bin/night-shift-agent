// main_test.go: re-exec тестового бинарника как --sandbox-child для интеграции run_script.
package ops

import (
	"os"
	"testing"

	"github.com/trash2bin/night-shift-agent/internal/sandbox"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "--sandbox-child" {
		os.Exit(sandbox.ChildMain(os.Args[2:]))
	}
	os.Exit(m.Run())
}
