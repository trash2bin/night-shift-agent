// wrappers_test.go: фикстуры снятия обёрток и вложенных вызовов.
package gate

import (
	"strings"
	"testing"
)

func TestWrappersRead(t *testing.T) {
	commands := []string{
		"sudo systemctl status nginx",
		"sudo -u postgres cat /var/log/postgresql/x.log",
		"sudo -n -u root cat /etc/hosts",
		"sudo -E cat /etc/hosts",
		"sudo -uroot cat /etc/hosts",
		"sudo -g wheel cat /etc/hosts",
		"env cat /etc/hosts",
		"env -i -- cat /etc/hosts",
		"env LANG=C grep error /var/log/nginx/error.log",
		"nice cat /etc/hosts",
		"nice -n 10 cat /etc/hosts",
		"nice -10 cat /etc/hosts",
		"timeout 5 cat /etc/hosts",
		"timeout -s KILL 5 cat /etc/hosts",
		"timeout -k 2 5 cat /etc/hosts",
		"sudo env nice -n 5 timeout 10 cat /etc/hosts",
		"command cat /etc/hosts",
		"command -v cat",
		"exec cat /etc/hosts",
		"busybox cat /etc/hosts",
		"time -p cat /etc/hosts",
		"nohup cat /etc/hosts",
		"setsid cat /etc/hosts",
		"stdbuf -oL cat /etc/hosts",
		"ionice -c 3 cat /etc/hosts",
	}
	for _, command := range commands {
		got := Classify(command)
		if got.Class != Read {
			t.Errorf("Classify(%q) = %s (%s), want read", command, got.Class, got.Rule)
		}
	}
}

func TestWrappersForbidden(t *testing.T) {
	cases := []struct {
		command string
		rule    string
	}{
		{"sudo -i", "wrapper-sudo-interactive"},
		{"sudo -s", "wrapper-sudo-interactive"},
		{"sudo --login", "wrapper-sudo-interactive"},
		{"sudo su -", "unprovable-su"},
		{"sudo bash -c 'systemctl restart nginx'", "wrapper-sudo-shell"},
		{"sudo -e /etc/nginx/nginx.conf", "wrapper-sudo-edit"},
		{"sudo", "wrapper-sudo-no-command"},
		{"sudo -l", "wrapper-sudo-no-command"},
		{"sudo -u root", "wrapper-sudo-no-command"},
		{"sudo -u", "wrapper-sudo-value"},
		{"sudo --unknown cat /etc/hosts", "wrapper-sudo-flag"},
		{"sudo $CMD", "wrapper-sudo-dynamic"},
		{"env", "wrapper-env-no-command"},
		{"env -i", "wrapper-env-no-command"},
		{"env -S 'cat /etc/hosts'", "wrapper-env-split"},
		{"env LD_PRELOAD=/tmp/x.so cat /etc/hosts", "forbidden-env-assignment"},
		{"env PATH=/tmp cat /etc/hosts", "forbidden-env-assignment"},
		{"env $X cat /etc/hosts", "wrapper-env-dynamic"},
		{"env --unknown cat /etc/hosts", "wrapper-env-flag"},
		{"nice", "wrapper-nice-no-command"},
		{"nice -n", "wrapper-nice-value"},
		{"nice --unknown cat /etc/hosts", "wrapper-nice-flag"},
		{"nice $N cat /etc/hosts", "wrapper-nice-dynamic"},
		{"timeout 10", "wrapper-timeout-no-command"},
		{"timeout 5 $CMD", "wrapper-timeout-dynamic"},
		{"timeout 5 $(cat cmd.txt)", "wrapper-timeout-dynamic"},
		{"timeout $T cat /etc/hosts", "wrapper-timeout-dynamic"},
		{"timeout -s", "wrapper-timeout-value"},
		{"timeout 5", "wrapper-timeout-no-command"},
		{"timeout --unknown 5 cat", "wrapper-timeout-flag"},
		{"timeout", "wrapper-timeout-duration"},
		{"exec", "wrapper-exec-no-command"},
		{"exec $CMD", "wrapper-exec-dynamic"},
		{"command", "wrapper-command-no-command"},
		{"command $CMD", "wrapper-command-dynamic"},
		{"builtin", "wrapper-builtin-no-command"},
		{"builtin $CMD", "wrapper-builtin-dynamic"},
		{"busybox", "wrapper-busybox-no-command"},
		{"busybox $CMD", "wrapper-busybox-dynamic"},
		{"busybox --list", "wrapper-busybox-flag"},
		{"su -", "unprovable-su"},
		{"pkexec cat /etc/hosts", "unprovable-su"},
		{"doas cat /etc/hosts", "unprovable-su"},
		{"unshare -r id", "unprovable-namespace"},
		{"nsenter -t 1 -m sh", "unprovable-namespace"},
		{"chroot /mnt sh", "unprovable-namespace"},
		{"busybox rm -rf /", "forbidden-rm"},
		{"nohup", "wrapper-nohup-no-command"},
		{"setsid", "wrapper-setsid-no-command"},
		{"stdbuf", "wrapper-stdbuf-no-command"},
		{"ionice", "wrapper-ionice-no-command"},
		{"/usr/bin/time", "wrapper-time-no-command"},
		{"stdbuf -o", "wrapper-stdbuf-value"},
		{"ionice -c", "wrapper-ionice-value"},
		{"/usr/bin/time -f", "wrapper-time-value"},
		{"setsid --unknown cat", "wrapper-setsid-flag"},
	}
	for _, tc := range cases {
		got := Classify(tc.command)
		if got.Class != Forbidden || got.Rule != tc.rule {
			t.Errorf("Classify(%q) = %s (%s), want forbidden (%s)", tc.command, got.Class, got.Rule, tc.rule)
		}
	}
}

func TestWrappersMutate(t *testing.T) {
	cases := []struct {
		command string
		rule    string
	}{
		{"env FOO=bar cat /etc/hosts", "assignment"},
		{"sudo -b cat /etc/hosts", "wrapper-sudo-background"},
		{"exec -c cat /etc/hosts", "wrapper-exec-flag"},
		{"/usr/bin/sudo cat /etc/hosts", "wrapper-path"},
		{"/bin/bash -c 'cat /etc/hosts'", "wrapper-path"},
		{"/usr/bin/time -p cat /etc/hosts", "wrapper-path"},
	}
	for _, tc := range cases {
		got := Classify(tc.command)
		if got.Class != Mutate || got.Rule != tc.rule {
			t.Errorf("Classify(%q) = %s (%s), want mutate (%s)", tc.command, got.Class, got.Rule, tc.rule)
		}
	}
}

func TestWrapperDepthLimit(t *testing.T) {
	command := strings.Repeat("sudo env ", 6) + "cat /etc/hosts"
	got := Classify(command)
	if got.Class != Forbidden || got.Rule != "wrapper-depth" {
		t.Fatalf("Classify(%q) = %s (%s), want forbidden (wrapper-depth)", command, got.Class, got.Rule)
	}
}
