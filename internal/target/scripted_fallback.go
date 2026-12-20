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
	return defaultResolutionFallback(nil)
}

// DefaultResolutionFallbackWithFiles дополняет виртуальную ФС существующими обычными файлами.
func DefaultResolutionFallbackWithFiles(files ...string) ScriptedFallback {
	regular := make(map[string]bool, len(files))
	for _, file := range files {
		if clean := path.Clean(file); clean != "." && clean != "/" {
			regular[clean] = true
		}
	}
	return defaultResolutionFallback(regular)
}

func defaultResolutionFallback(regular map[string]bool) ScriptedFallback {
	return func(cmd Command) (Result, bool, error) {
		argv := cmd.Argv
		if len(argv) == 0 {
			return Result{}, false, nil
		}
		rest, user, _ := stripSudoPrefix(argv)
		if len(rest) == 0 {
			return Result{}, false, nil
		}
		if len(rest) == 1 && rest[0] == "pwd" {
			return Result{ExitCode: 0, Stdout: []byte("/home/ops\n")}, true, nil
		}
		if len(rest) >= 3 && rest[0] == "readlink" && rest[1] == "-f" {
			target := lastArg(rest)
			if target == "" {
				return Result{ExitCode: 1}, true, nil
			}
			return Result{ExitCode: 0, Stdout: []byte(target + "\n")}, true, nil
		}
		if target, format, ok := statQuery(rest); ok {
			target = path.Clean(target)
			if knownFakeFile(target, regular) {
				switch format {
				case "%F %a %d %i":
					mode := "644"
					if isFakeBinary(target) {
						mode = "755"
					}
					out := fmt.Sprintf("regular file %s 1 %d\n", mode, fakeInode(target))
					return Result{ExitCode: 0, Stdout: []byte(out)}, true, nil
				case "%F %h %d %i":
					out := fmt.Sprintf("regular file 1 1 %d\n", fakeInode(target))
					return Result{ExitCode: 0, Stdout: []byte(out)}, true, nil
				case "%F":
					return Result{ExitCode: 0, Stdout: []byte("regular file\n")}, true, nil
				case "%d:%i":
					return Result{ExitCode: 0, Stdout: []byte("1:" + strconv.Itoa(fakeInode(target)) + "\n")}, true, nil
				case "%a":
					mode := "644"
					if isFakeBinary(target) {
						mode = "755"
					}
					return Result{ExitCode: 0, Stdout: []byte(mode + "\n")}, true, nil
				}
			}
			switch format {
			case "%F":
				if target == "/tmp" || target == "/home/ops" {
					return Result{ExitCode: 0, Stdout: []byte("directory\n")}, true, nil
				}
				stderr := "stat: cannot stat '" + target + "': No such file or directory\n"
				return Result{ExitCode: 1, Stderr: []byte(stderr)}, true, nil
			case "%F %h %d %i":
				if target == "/tmp" || target == "/home/ops" {
					out := fmt.Sprintf("directory 2 1 %d\n", fakeInode(target))
					return Result{ExitCode: 0, Stdout: []byte(out)}, true, nil
				}
				out := fmt.Sprintf("regular file 1 1 %d\n", fakeInode(target))
				return Result{ExitCode: 0, Stdout: []byte(out)}, true, nil
			case "%F %a %d %i", "%d:%i", "%a":
				return Result{ExitCode: 1}, true, nil
			}
		}
		if len(rest) >= 4 && rest[0] == "head" && rest[1] == "-c" && rest[2] == "4" {
			target := lastArg(rest)
			if isFakeBinary(target) {
				return Result{ExitCode: 0, Stdout: []byte{0x7f, 'E', 'L', 'F'}}, true, nil
			}
			return Result{ExitCode: 1}, true, nil
		}
		if len(rest) >= 3 && rest[0] == "sha256sum" {
			target := lastArg(rest)
			if knownFakeFile(target, regular) {
				sum := sha256.Sum256([]byte("ELF:" + target))
				out := hex.EncodeToString(sum[:]) + "  " + target + "\n"
				return Result{ExitCode: 0, Stdout: []byte(out)}, true, nil
			}
			return Result{ExitCode: 1}, true, nil
		}
		if shIndex := shellScriptIndex(rest); shIndex >= 0 {
			script := rest[shIndex+2]
			args := rest[shIndex+4:]
			switch {
			case strings.Contains(script, "present:"):
				if len(args) == 0 {
					return Result{ExitCode: 2}, true, nil
				}
				return fakeWriteIdentity(args[0], regular), true, nil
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

func stripSudoPrefix(argv []string) (rest []string, user string, sudo bool) {
	if len(argv) == 0 || argv[0] != "sudo" {
		return argv, "", false
	}
	user = "root"
	i := 1
	for i < len(argv) {
		token := argv[i]
		if token == "--" {
			i++
			break
		}
		if token == "-" || !strings.HasPrefix(token, "-") {
			break
		}
		switch {
		case token == "-u" || token == "--user":
			if i+1 >= len(argv) {
				return nil, user, true
			}
			user = argv[i+1]
			i += 2
		case strings.HasPrefix(token, "--user="):
			user = strings.TrimPrefix(token, "--user=")
			i++
		case strings.HasPrefix(token, "-u") && len(token) > 2:
			user = token[2:]
			i++
		case token == "-g" || token == "--group" || token == "-h" || token == "--host" ||
			token == "-p" || token == "--prompt" || token == "-D" || token == "--chdir" ||
			token == "-R" || token == "--chroot" || token == "-C" || token == "--close-from" ||
			token == "-U" || token == "--other-user" || token == "-r" || token == "--role" ||
			token == "-t" || token == "--type" || token == "-T" || token == "--command-timeout":
			i += 2
		default:
			i++
		}
	}
	if i > len(argv) {
		i = len(argv)
	}
	return argv[i:], user, true
}

func statQuery(argv []string) (target, format string, ok bool) {
	if len(argv) < 4 || argv[0] != "stat" {
		return "", "", false
	}
	index := 1
	if argv[index] == "-L" {
		index++
	}
	if index+1 >= len(argv) || argv[index] != "-c" {
		return "", "", false
	}
	return lastArg(argv), argv[index+1], true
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

func knownFakeFile(target string, regular map[string]bool) bool {
	clean := path.Clean(target)
	return regular[clean] || isFakeBinary(clean)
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

func fakeWritable(target, user string) string {
	clean := path.Clean(target)
	rootOnly := []string{"/root", "/etc/ssl/private", "/etc/sudoers.d"}
	for _, dir := range rootOnly {
		if clean == dir || strings.HasPrefix(clean, dir+"/") {
			if user == "root" {
				return ExpectedWritable
			}
			return ActualNotWritable
		}
	}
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

func fakeWriteIdentity(target string, regular map[string]bool) Result {
	clean := path.Clean(target)
	if clean == "/tmp" || clean == "/home/ops" {
		out := fmt.Sprintf("present:directory:1:%d:2\n", fakeInode(clean))
		return Result{ExitCode: 0, Stdout: []byte(out)}
	}
	if knownFakeFile(clean, regular) {
		out := fmt.Sprintf("present:regular file:1:%d:1\n", fakeInode(clean))
		return Result{ExitCode: 0, Stdout: []byte(out)}
	}
	return Result{ExitCode: 0, Stdout: []byte(WriteIdentityMissing + "\n")}
}
