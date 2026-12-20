//go:build unix

// state_dir_owner_unix.go: проверка владельца state_dir на unix-системах.
package config

import (
	"os"
	"syscall"
)

func stateDirOwnerUID(info os.FileInfo) (int, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}
