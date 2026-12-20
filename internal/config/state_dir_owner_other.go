//go:build !unix

// state_dir_owner_other.go: владелец state_dir проверяется только на unix-системах.
package config

import "os"

func stateDirOwnerUID(os.FileInfo) (int, bool) {
	return os.Geteuid(), true
}
