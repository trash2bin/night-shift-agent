// scripted_fallback.go: виртуальный target для тестов резолва command и предусловий.
package target

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
)

var fakeBinaryDirs = []string{
	"/usr/bin/", "/bin/", "/usr/sbin/", "/sbin/", "/usr/local/bin/", "/usr/local/sbin/",
}

var fakeSearchDirs = []string{
	"/usr/bin", "/bin",
}

// DefaultResolutionFallback отвечает на служебные чтения планировщика и предусловий
// по виртуальной ФС: стандартные PATH-бинарники — ELF, writable зависит от пользователя.
func DefaultResolutionFallback() ScriptedFallback {
	return func(cmd Command) (Result, bool, error) {
		argv := cmd.Argv
		if len(argv) == 0 {
			return Result{}, false, nil
		}
		if len(argv) == 1 && argv[0] == "pwd" {
			return Result{ExitCode: 0, Stdout: []byte("/home/ops\n")}, true, nil
		}
		if len(argv) >= 3 && argv[0] == "readlink" && argv[1] == "-f" {
			target := lastArg(argv)
			if isFakeBinary(target) {
				return Result{ExitCode: 0, Stdout: []byte(target + "\n")}, true, nil
			}
			return Result{ExitCode: 1}, true, nil
		}
		if len(argv) >= 4 && argv[0] == "stat" && argv[1] == "-c" {
			target := lastArg(argv)
			switch argv[2] {
			case "%F %a %d %i":
				if isFakeBinary(target) {
					out := fmt.Sprintf("regular file 755 1 %d\n", fakeInode(target))
					return Result{ExitCode: 0, Stdout: []byte(out)}, true, nil
				}
				return Result{ExitCode: 1}, true, nil
			case "%F":
				if target == "/tmp" || target == "/home/ops" {
					return Result{ExitCode: 0, Stdout: []byte("directory\n")}, true, nil
				}
				stderr := "stat: cannot stat '" + target + "': No such file or directory\n"
				return Result{ExitCode: 1, Stderr: []byte(stderr)}, true, nil
			case "%d:%i":
				if isFakeBinary(target) {
					return Result{ExitCode: 0, Stdout: []byte("1:" + strconv.Itoa(fakeInode(target)) + "\n")}, true, nil
				}
				return Result{ExitCode: 1}, true, nil
			case "%a":
				if isFakeBinary(target) {
					return Result{ExitCode: 0, Stdout: []byte("755\n")}, true, nil
				}
				return Result{ExitCode: 1}, true, nil
			}
		}
		if len(argv) >= 4 && argv[0] == "head" && argv[1] == "-c" && argv[2] == "4" {
			target := lastArg(argv)
			if isFakeBinary(target) {
				return Result{ExitCode: 0, Stdout: []byte{0x7f, 'E', 'L', 'F'}}, true, nil
			}
			return Result{ExitCode: 1}, true, nil
		}
		if len(argv) >= 3 && argv[0] == "sha256sum" {
			target := lastArg(argv)
			if isFakeBinary(target) {
				sum := sha256.Sum256([]byte("ELF:" + target))
				out := hex.EncodeToString(sum[:]) + "  " + target + "\n"
				return Result{ExitCode: 0, Stdout: []byte(out)}, true, nil
			}
			return Result{ExitCode: 1}, true, nil
		}
		if shIndex := shellScriptIndex(argv); shIndex >= 0 {
			script := argv[shIndex+2]
			args := argv[shIndex+4:]
			user := sudoUserBefore(argv[:shIndex])
			switch {
			case strings.Contains(script, "not-writable"):
				if len(args) == 0 {
					return Result{ExitCode: 0, Stdout: []byte("not-writable\n")}, true, nil
				}
				return Result{ExitCode: 0, Stdout: []byte(fakeWritable(args[0], user) + "\n")}, true, nil
			case strings.Contains(script, "for dir in $PATH"):
				if len(args) == 0 {
					return Result{ExitCode: 1}, true, nil
				}
				name := args[0]
				search := fakeSearchDirs
				if len(args) > 1 && args[1] != "" {
					search = strings.Split(args[1], ":")
				}
				for _, dir := range search {
					candidate := path.Join(dir, name)
					if isFakeBinary(candidate) {
						return Result{ExitCode: 0, Stdout: []byte(candidate + "\n")}, true, nil
					}
				}
				return Result{ExitCode: 1}, true, nil
			}
		}
		return Result{}, false, nil
	}
}

func lastArg(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	return argv[len(argv)-1]
}

func isFakeBinary(p string) bool {
	clean := path.Clean(p)
	return slices.ContainsFunc(fakeBinaryDirs, func(dir string) bool {
		return strings.HasPrefix(clean, dir)
	})
}

func fakeInode(p string) int {
	sum := 0
	for _, b := range []byte(p) {
		sum = sum*33 + int(b)
	}
	if sum < 0 {
		sum = -sum
	}
	return 1000 + sum%1000000
}

func shellScriptIndex(argv []string) int {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == "sh" && argv[i+1] == "-c" {
			// Только служебные вызовы: после -c должен идти маркер резолва/writable.
			if i+2 < len(argv) {
				return i
			}
		}
	}
	return -1
}

func sudoUserBefore(prefix []string) string {
	if len(prefix) == 0 || prefix[0] != "sudo" {
		return ""
	}
	user := "root"
	for i := 1; i < len(prefix); i++ {
		if (prefix[i] == "-u" || prefix[i] == "--user") && i+1 < len(prefix) {
			user = prefix[i+1]
			i++
		}
	}
	return user
}

func fakeWritable(target, user string) string {
	clean := path.Clean(target)
	systemDirs := []string{"/bin", "/sbin", "/usr/bin", "/usr/sbin", "/usr/local/bin", "/usr/local/sbin"}
	for _, dir := range systemDirs {
		if clean == dir || strings.HasPrefix(clean, dir+"/") {
			if user == "root" {
				return ExpectedWritable
			}
			return ActualNotWritable
		}
	}
	return ExpectedWritable
}
