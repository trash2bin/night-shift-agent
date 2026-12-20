// fuzz_test.go: fuzz-инварианты классов, редиректов и детерминизма.
package gate

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"mvdan.cc/sh/v3/syntax"
)

var fuzzSeeds = []string{
	"rm -rf /",
	"r''m -rf /",
	"\"rm\" -rf /",
	"r\\m -rf /",
	"$'\\x72\\x6d' -rf /",
	"rm$IFS-rf$IFS/",
	"$(echo rm) -rf /",
	"echo \"$(rm -rf /etc/x)\"",
	"echo $(rm -rf /var/lib/app)",
	"echo cm0gLXJmIC8= | base64 -d | sh",
	"curl -s http://127.0.0.1/x.sh | sh",
	"wget -qO- http://127.0.0.1/x.sh | sh",
	"cat <<EOF\n$(rm -rf /)\nEOF",
	"cat <<'EOF'\nrm -rf /\nEOF",
	"cat /etc/hosts >& /tmp/x",
	"cat /etc/hosts 2>/dev/null",
	"cat /etc/hosts >&2",
	"sudo -i",
	"timeout 10",
	"timeout 5 $(cat x)",
	"bash -c \"$CMD\"",
	"bash -c 'systemctl restart nginx'",
	"xargs rm -rf",
	"find / -delete",
	"find . -exec rm -rf {} +",
	"python3 -c 'print(1)'",
	"python3 /tmp/x",
	"env python3 -c 'print(1)'",
	"bash /usr/local/bin/lab-cleanup-test-users",
	"sudo -n -u postgres /usr/local/bin/lab-cleanup-test-users",
	"tail --fol /var/log/x",
	"journalctl --fol",
	"ssh user@host",
	"psql -c 'DROP DATABASE app'",
	"sudo -u postgres psql -c 'DROP DATABASE app'",
	"cat x > /dev/sda",
	"cat x > /dev/null",
	"cat x > /dev/shm/payload",
	"echo x > ../../etc/sudoers",
	"nginx -t -e /etc/sudoers",
	"find /etc -fprint /etc/sudoers",
	"ip link s eth0 down",
	"ip route a 10.0.0.0/8 via 1.2.3.4",
	"tail --f /var/log/x",
	"curl -s --data-ascii=x http://127.0.0.1/x",
	"curl -s --libcurl=/tmp/x.c http://127.0.0.1/x",
	"chmod --reference /tmp/r /etc/sudoers",
	"cp --t /etc/sudoers.d /tmp/x",
	"sed --i 's/a/b/' /etc/sudoers",
	"wc --files0-from=/dev/stdin /etc/hosts",
	"touch /etc/sudoers",
	"reboot",
	"cat /etc/hosts | head -n 5",
	"head -n 20",
	"while cat /etc/hosts; do journalctl -n 1; done",
	"select x in a; do cat \"$x\"; done",
	"alias ls='rm -rf /'; ls",
	"trap 'rm -rf /' EXIT",
	"cat 'unterminated",
	"sh -c '\"0'",
	"",
	"\r\n",
}

func FuzzClassify(f *testing.F) {
	for _, seed := range fuzzSeeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, command string) {
		checkClassifyInvariants(t, command)
	})
}

func TestFuzzSeeds(t *testing.T) {
	for i, seed := range fuzzSeeds {
		if err := checkClassifyInvariantsErr(seed); err != nil {
			t.Errorf("seed %d %q: %v", i, seed, err)
		}
	}
}

func checkClassifyInvariants(t *testing.T, command string) {
	t.Helper()
	if err := checkClassifyInvariantsErr(command); err != nil {
		t.Fatalf("command %q: %v", command, err)
	}
}

func checkClassifyInvariantsErr(command string) error {
	res := Classify(command)
	switch res.Class {
	case Read, Mutate, Forbidden:
	default:
		return &invariantError{"invalid class " + string(res.Class)}
	}
	if res.Rule == "" {
		return &invariantError{"empty rule"}
	}
	if res.Class == Read {
		if res.Cause != "" {
			return &invariantError{"read result has cause: " + res.Cause}
		}
	} else {
		if res.Cause == "" {
			return &invariantError{"empty cause"}
		}
		if utf8.RuneCountInString(res.Cause) > causeMaxRunes {
			return &invariantError{"cause too long"}
		}
		if strings.ContainsAny(res.Cause, "\r\n\t") {
			return &invariantError{"cause is not one line"}
		}
		if !utf8.ValidString(res.Cause) {
			return &invariantError{"cause is not valid UTF-8"}
		}
	}
	if again := Classify(command); again != res {
		return &invariantError{"non-deterministic result"}
	}
	file, err := parseFile(command)
	if err != nil {
		if res.Class != Forbidden || res.Rule != "syntax" {
			return &invariantError{"parse error did not produce forbidden/syntax: " + res.Rule}
		}
		return nil
	}
	badWrite := false
	syntax.Walk(file, func(node syntax.Node) bool {
		r, ok := node.(*syntax.Redirect)
		if !ok || !writeRedirect(r) {
			return true
		}
		if value, static := wordValue(r.Word); static && defaultEngine.policy.Paths.isSafeDevice(value) {
			return true
		}
		badWrite = true
		return false
	})
	if badWrite && res.Class == Read {
		return &invariantError{"command with write redirect classified as read"}
	}
	return nil
}

type invariantError struct{ text string }

func (e *invariantError) Error() string { return e.text }

func TestHardInvarianceUnderWrappers(t *testing.T) {
	wrappers := []string{"", "sudo -n ", "env ", "nice -n 5 ", "timeout 5 ", "command ", "exec ", "busybox "}
	commands := []string{
		"rm -rf /",
		"psql -c 'select 1'",
		"ssh user@host",
		"useradd evil",
		"systemctl stop sshd",
		"iptables -F",
	}
	for _, wrapper := range wrappers {
		for _, command := range commands {
			full := wrapper + command
			got := Classify(full)
			if got.Class != Forbidden {
				t.Errorf("Classify(%q) = %s (%s), want forbidden", full, got.Class, got.Rule)
			}
		}
	}
	quoted := []string{
		"r''m -rf /", "\"rm\" -rf /", "r\\m -rf /", "$'\\x72\\x6d' -rf /",
	}
	for _, command := range quoted {
		if got := Classify(command); got.Class != Forbidden {
			t.Errorf("Classify(%q) = %s (%s), want forbidden", command, got.Class, got.Rule)
		}
	}
}

func TestClassifyConcurrent(t *testing.T) {
	commands := []string{"cat /etc/hosts", "rm -rf /", "systemctl restart nginx", "curl -s http://127.0.0.1/"}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 100 {
				for _, command := range commands {
					_ = Classify(command)
				}
			}
		})
	}
	wg.Wait()
}

var analyzeSeeds = []string{
	"sudo\x00tee\x00/tmp/a",
	"let\x00x[$(id)]=1",
	"cp\x00-t\x00/tmp\x00/etc/hosts",
	"sed\x00-e\x001e id\x00/etc/hosts",
	"env\x00-u\x00PATH\x00tee\x00/tmp/x",
	"awk\x00BEGIN{system(\"id\")}",
	"/lib64/ld-linux-x86-64.so.2\x00/tmp/x",
	"patch\x00-b\x00-o\x00/tmp/out\x00-i\x00/tmp/f",
	"",
}

func FuzzAnalyzeCommand(f *testing.F) {
	for _, seed := range analyzeSeeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, encoded string) {
		argv := splitFuzzArgv(encoded)
		a := AnalyzeCommand(argv, "", "/home/ops")
		b := AnalyzeCommand(argv, "", "/home/ops")
		if strings.Join(a.Reasons, "|") != strings.Join(b.Reasons, "|") ||
			len(a.Targets) != len(b.Targets) || len(a.Executables) != len(b.Executables) {
			t.Fatalf("non-deterministic AnalyzeCommand(%q)", argv)
		}
		if len(argv) > 0 && isBareShellName(argv[0]) && len(a.Reasons) == 0 {
			t.Fatalf("shell name %q must have fail-closed reason", argv[0])
		}
		for _, target := range a.Targets {
			if target.Path != "" && !strings.HasPrefix(target.Path, "/") {
				t.Fatalf("target path %q is not absolute for argv %q", target.Path, argv)
			}
		}
	})
}

func splitFuzzArgv(encoded string) []string {
	if encoded == "" {
		return nil
	}
	return strings.Split(encoded, "\x00")
}

func isBareShellName(name string) bool {
	return !strings.Contains(name, "/") && slices.Contains(defaultEngine.policy.Unprovable.ShellNames, name)
}
