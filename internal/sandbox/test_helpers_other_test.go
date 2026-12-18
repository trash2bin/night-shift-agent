//go:build !linux

// test_helpers_other_test.go: запись исполняемого файла-заглушки для теста не-Linux.
package sandbox

import "os"

func writeExecutable(path string) error {
	return os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755)
}
