// wrappers_test.go: фикстуры снятия обёрток и вложенных вызовов.
package gate

import (
	"reflect"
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

func testSudoPolicy() OptionPolicy {
	return OptionPolicy{
		Command:            "sudo",
		ValueFlags:         []string{"-u", "--user", "-g", "--group", "-D", "--chdir"},
		OptionalValueFlags: []string{"-p", "--preserve-env"},
		BoolFlags:          []string{"-n", "--non-interactive", "-E"},
		Actions: []FlagAction{
			{Action: "interactive", Flags: []string{"-i", "--login"}},
			{Action: "edit", Flags: []string{"-e", "--edit"}},
			{Action: "background", Flags: []string{"-b", "--background"}},
		},
	}
}

func TestScanWrapperArgs(t *testing.T) {
	spec := testSudoPolicy()
	cases := []struct {
		name        string
		args        []string
		wantIndex   int
		wantFlags   []wrapperFlag
		wantActions []string
		wantErr     string
	}{
		{name: "empty", args: nil},
		{name: "double dash", args: []string{"--"}, wantIndex: 1},
		{name: "double dash leaves rest", args: []string{"--", "cat"}, wantIndex: 1},
		{name: "command stops scan", args: []string{"cat", "-n"}},
		{name: "single dash stops scan", args: []string{"-", "-n"}},
		{
			name:      "bool short",
			args:      []string{"-n"},
			wantIndex: 1,
			wantFlags: []wrapperFlag{{Flag: "-n", Kind: "bool"}},
		},
		{
			name:      "bool short before command",
			args:      []string{"-n", "cat"},
			wantIndex: 1,
			wantFlags: []wrapperFlag{{Flag: "-n", Kind: "bool"}},
		},
		{
			name:      "bool short cluster",
			args:      []string{"-nE"},
			wantIndex: 1,
			wantFlags: []wrapperFlag{{Flag: "-n", Kind: "bool"}, {Flag: "-E", Kind: "bool"}},
		},
		{
			name:      "bool long",
			args:      []string{"--non-interactive"},
			wantIndex: 1,
			wantFlags: []wrapperFlag{{Flag: "--non-interactive", Kind: "bool"}},
		},
		{
			name:      "bool long unique prefix",
			args:      []string{"--non"},
			wantIndex: 1,
			wantFlags: []wrapperFlag{{Flag: "--non-interactive", Kind: "bool"}},
		},
		{
			name:      "value long equals",
			args:      []string{"--user=root"},
			wantIndex: 1,
			wantFlags: []wrapperFlag{{Flag: "--user", Value: "root", Kind: "value"}},
		},
		{
			name:      "value long separate",
			args:      []string{"--user", "root"},
			wantIndex: 2,
			wantFlags: []wrapperFlag{{Flag: "--user", Value: "root", Kind: "value"}},
		},
		{
			name:      "value long prefix consumes next",
			args:      []string{"--u", "root"},
			wantIndex: 2,
			wantFlags: []wrapperFlag{{Flag: "--user", Value: "root", Kind: "value"}},
		},
		{
			name:    "value long missing",
			args:    []string{"--user"},
			wantErr: "value",
		},
		{
			name:      "optional long bare",
			args:      []string{"--preserve-env"},
			wantIndex: 1,
			wantFlags: []wrapperFlag{{Flag: "--preserve-env", Value: "", Kind: "optional"}},
		},
		{
			name:      "optional long equals",
			args:      []string{"--preserve-env=PATH"},
			wantIndex: 1,
			wantFlags: []wrapperFlag{{Flag: "--preserve-env", Value: "PATH", Kind: "optional"}},
		},
		{
			name:      "optional long prefix keeps command",
			args:      []string{"--preserve", "cat"},
			wantIndex: 1,
			wantFlags: []wrapperFlag{{Flag: "--preserve-env", Value: "", Kind: "optional"}},
		},
		{
			name:    "bool long rejects value",
			args:    []string{"--non-interactive=x"},
			wantErr: "flag",
		},
		{
			name:    "action long rejects value",
			args:    []string{"--login=x"},
			wantErr: "flag",
		},
		{
			name:        "action long",
			args:        []string{"--login"},
			wantIndex:   1,
			wantActions: []string{"interactive"},
		},
		{
			name:        "action long prefix",
			args:        []string{"--log", "cat"},
			wantIndex:   1,
			wantActions: []string{"interactive"},
		},
		{
			name:        "multiple actions",
			args:        []string{"--edit", "--background"},
			wantIndex:   2,
			wantActions: []string{"edit", "background"},
		},
		{
			name:    "unknown long",
			args:    []string{"--nope"},
			wantErr: "flag",
		},
		{
			name:    "unknown long resets partial",
			args:    []string{"-n", "--nope"},
			wantErr: "flag",
		},
		{
			name:    "missing value resets partial",
			args:    []string{"-n", "-u"},
			wantErr: "value",
		},
		{
			name:      "value short embedded",
			args:      []string{"-uroot"},
			wantIndex: 1,
			wantFlags: []wrapperFlag{{Flag: "-u", Value: "root", Kind: "value"}},
		},
		{
			name:      "bool then value consumes next",
			args:      []string{"-nu", "root"},
			wantIndex: 2,
			wantFlags: []wrapperFlag{{Flag: "-n", Kind: "bool"}, {Flag: "-u", Value: "root", Kind: "value"}},
		},
		{
			name:      "value short embedded single char",
			args:      []string{"-un"},
			wantIndex: 1,
			wantFlags: []wrapperFlag{{Flag: "-u", Value: "n", Kind: "value"}},
		},
		{
			name:    "value short missing",
			args:    []string{"-u"},
			wantErr: "value",
		},
		{
			name:      "value short consumes command",
			args:      []string{"-u", "cat"},
			wantIndex: 2,
			wantFlags: []wrapperFlag{{Flag: "-u", Value: "cat", Kind: "value"}},
		},
		{
			name:        "action short",
			args:        []string{"-i"},
			wantIndex:   1,
			wantActions: []string{"interactive"},
		},
		{
			name:        "bool then action",
			args:        []string{"-ni"},
			wantIndex:   1,
			wantFlags:   []wrapperFlag{{Flag: "-n", Kind: "bool"}},
			wantActions: []string{"interactive"},
		},
		{
			name:        "action before bool",
			args:        []string{"-in"},
			wantIndex:   1,
			wantFlags:   []wrapperFlag{{Flag: "-n", Kind: "bool"}},
			wantActions: []string{"interactive"},
		},
		{
			name:        "background action short",
			args:        []string{"-b"},
			wantIndex:   1,
			wantActions: []string{"background"},
		},
		{
			name:      "optional short empty",
			args:      []string{"-p"},
			wantIndex: 1,
			wantFlags: []wrapperFlag{{Flag: "-p", Kind: "optional"}},
		},
		{
			name:      "optional short embedded",
			args:      []string{"-pPATH"},
			wantIndex: 1,
			wantFlags: []wrapperFlag{{Flag: "-p", Value: "PATH", Kind: "optional"}},
		},
		{
			name:      "bool then optional short",
			args:      []string{"-np"},
			wantIndex: 1,
			wantFlags: []wrapperFlag{{Flag: "-n", Kind: "bool"}, {Flag: "-p", Kind: "optional"}},
		},
		{
			name:      "optional short eats rest",
			args:      []string{"-pn"},
			wantIndex: 1,
			wantFlags: []wrapperFlag{{Flag: "-p", Value: "n", Kind: "optional"}},
		},
		{
			name:    "unknown short",
			args:    []string{"-x"},
			wantErr: "flag",
		},
		{
			name:    "unknown in cluster resets",
			args:    []string{"-nN"},
			wantErr: "flag",
		},
		{
			name:    "action then unknown resets actions",
			args:    []string{"-bcredit"},
			wantErr: "flag",
		},
		{
			name:    "action with equals is unknown",
			args:    []string{"-i=x"},
			wantErr: "flag",
		},
		{
			name:    "legacy disabled treats adjustment as flag",
			args:    []string{"-10", "cat"},
			wantErr: "flag",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			index, flags, actions, errKind := scanWrapperArgs(tc.args, spec)
			if index != tc.wantIndex || errKind != tc.wantErr ||
				!reflect.DeepEqual(flags, tc.wantFlags) || !reflect.DeepEqual(actions, tc.wantActions) {
				t.Fatalf("scanWrapperArgs(%v) = %d, %+v, %+v, %q; want %d, %+v, %+v, %q",
					tc.args, index, flags, actions, errKind,
					tc.wantIndex, tc.wantFlags, tc.wantActions, tc.wantErr)
			}
		})
	}
}

func TestScanWrapperArgsLegacyAdjustment(t *testing.T) {
	spec := OptionPolicy{
		Command:          "nice",
		ValueFlags:       []string{"-n", "--adjustment"},
		BoolFlags:        []string{"--help"},
		LegacyAdjustment: true,
	}
	cases := []struct {
		name        string
		args        []string
		wantIndex   int
		wantFlags   []wrapperFlag
		wantActions []string
		wantErr     string
	}{
		{name: "negative legacy", args: []string{"-10", "cat"}, wantIndex: 1},
		// scanWrapperArgs проверяет не-'-' раньше legacy: "+5" остаётся командой.
		{name: "positive legacy is not skipped", args: []string{"+5", "cat"}, wantIndex: 0},
		{
			name:      "legacy before flag",
			args:      []string{"-10", "-n", "5", "cat"},
			wantIndex: 3,
			wantFlags: []wrapperFlag{{Flag: "-n", Value: "5", Kind: "value"}},
		},
		{name: "double dash digits is long flag", args: []string{"--5", "cat"}, wantErr: "flag"},
		{
			name:      "long prefix help",
			args:      []string{"--hel", "cat"},
			wantIndex: 1,
			wantFlags: []wrapperFlag{{Flag: "--help", Kind: "bool"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			index, flags, actions, errKind := scanWrapperArgs(tc.args, spec)
			if index != tc.wantIndex || errKind != tc.wantErr ||
				!reflect.DeepEqual(flags, tc.wantFlags) || !reflect.DeepEqual(actions, tc.wantActions) {
				t.Fatalf("scanWrapperArgs(%v) = %d, %+v, %+v, %q; want %d, %+v, %+v, %q",
					tc.args, index, flags, actions, errKind,
					tc.wantIndex, tc.wantFlags, tc.wantActions, tc.wantErr)
			}
		})
	}
}

func TestScanWrapperArgsAmbiguousPrefix(t *testing.T) {
	spec := OptionPolicy{
		Command:    "x",
		ValueFlags: []string{"--output", "--out-dir"},
		BoolFlags:  []string{"--output-format"},
	}
	if _, _, _, errKind := scanWrapperArgs([]string{"--out", "x"}, spec); errKind != "flag" {
		t.Fatalf("ambiguous prefix error = %q, want flag", errKind)
	}
	index, flags, actions, errKind := scanWrapperArgs([]string{"--output", "x"}, spec)
	if errKind != "" || index != 2 || !reflect.DeepEqual(flags, []wrapperFlag{{Flag: "--output", Value: "x", Kind: "value"}}) || actions != nil {
		t.Fatalf("exact flag = %d, %+v, %+v, %q", index, flags, actions, errKind)
	}
}

func TestScanOptions(t *testing.T) {
	spec := testSudoPolicy()
	dyn := arg{value: "$X", raw: "$X", static: false}
	cases := []struct {
		name        string
		rest        []arg
		wantIndex   int
		wantActions []string
		wantErr     string
	}{
		{name: "empty", rest: nil},
		{name: "double dash", rest: staticArgs("--"), wantIndex: 1},
		{name: "double dash leaves rest", rest: staticArgs("--", "cat"), wantIndex: 1},
		{name: "double dash ignores dynamic tail", rest: []arg{{value: "--", raw: "--", static: true}, dyn}, wantIndex: 1},
		{name: "command stops scan", rest: staticArgs("cat", "-n")},
		{name: "single dash stops scan", rest: staticArgs("-", "-n")},
		{name: "dynamic first", rest: []arg{dyn}, wantErr: "dynamic"},
		{name: "dynamic after flag resets", rest: []arg{{value: "-n", raw: "-n", static: true}, dyn}, wantErr: "dynamic"},
		{name: "dynamic after action resets", rest: []arg{{value: "-i", raw: "-i", static: true}, dyn}, wantErr: "dynamic"},
		{name: "bool short", rest: staticArgs("-n", "cat"), wantIndex: 1},
		{name: "bool cluster", rest: staticArgs("-nE", "cat"), wantIndex: 1},
		{name: "bool long", rest: staticArgs("--non-interactive", "cat"), wantIndex: 1},
		{name: "bool long rejects value", rest: staticArgs("--non-interactive=1", "cat"), wantErr: "flag"},
		{name: "long without prefix match", rest: staticArgs("--non", "cat"), wantErr: "flag"},
		{name: "value long equals", rest: staticArgs("--user=root", "cat"), wantIndex: 1},
		{name: "value long equals then flag", rest: staticArgs("--user=root", "-n", "cat"), wantIndex: 2},
		{name: "value long separate", rest: staticArgs("--user", "root", "cat"), wantIndex: 2},
		{name: "value long missing", rest: staticArgs("--user"), wantErr: "value"},
		{name: "value long dynamic next", rest: []arg{{value: "--user", raw: "--user", static: true}, dyn}, wantErr: "value"},
		{name: "value long consumes double dash", rest: staticArgs("--user", "--", "cat"), wantIndex: 2},
		{name: "optional long", rest: staticArgs("--preserve-env", "cat"), wantIndex: 1},
		{name: "optional long equals", rest: staticArgs("--preserve-env=PATH", "cat"), wantIndex: 1},
		{name: "action long", rest: staticArgs("--login", "cat"), wantIndex: 1, wantActions: []string{"interactive"}},
		{name: "action long rejects value", rest: staticArgs("--login=1"), wantErr: "flag"},
		{name: "multiple actions", rest: staticArgs("--edit", "--background"), wantIndex: 2, wantActions: []string{"edit", "background"}},
		{name: "actions kept before command", rest: staticArgs("--login", "-n", "cat"), wantIndex: 2, wantActions: []string{"interactive"}},
		{name: "unknown long", rest: staticArgs("--unknown", "cat"), wantErr: "flag"},
		{name: "unknown long after action", rest: staticArgs("-i", "--unknown"), wantErr: "flag"},
		{name: "unknown short after action", rest: staticArgs("-i", "-X"), wantErr: "flag"},
		{name: "missing value after action", rest: staticArgs("-i", "-u"), wantErr: "value"},
		{name: "value short embedded", rest: staticArgs("-uroot", "cat"), wantIndex: 1},
		{name: "value short separate", rest: staticArgs("-u", "root", "cat"), wantIndex: 2},
		{name: "value short missing", rest: staticArgs("-u"), wantErr: "value"},
		{name: "value short dynamic next", rest: []arg{{value: "-u", raw: "-u", static: true}, dyn}, wantErr: "value"},
		{name: "bool then value consumes next", rest: staticArgs("-nu", "root", "cat"), wantIndex: 2},
		{name: "action short", rest: staticArgs("-i", "cat"), wantIndex: 1, wantActions: []string{"interactive"}},
		{name: "bool then action", rest: staticArgs("-ni", "cat"), wantIndex: 1, wantActions: []string{"interactive"}},
		{name: "action then bool", rest: staticArgs("-in", "cat"), wantIndex: 1, wantActions: []string{"interactive"}},
		{name: "optional short keeps next", rest: staticArgs("-p", "cat"), wantIndex: 1},
		{name: "optional short embedded", rest: staticArgs("-pPATH", "-n", "cat"), wantIndex: 2},
		{name: "bool then optional short", rest: staticArgs("-np", "cat"), wantIndex: 1},
		{name: "optional short eats rest", rest: staticArgs("-pn", "cat"), wantIndex: 1},
		{name: "unknown short", rest: staticArgs("-x"), wantErr: "flag"},
		{name: "unknown in cluster", rest: staticArgs("-nN"), wantErr: "flag"},
		{name: "action with equals is unknown", rest: staticArgs("-i=x"), wantErr: "flag"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			index, actions, errKind := scanOptions(tc.rest, spec)
			if index != tc.wantIndex || errKind != tc.wantErr || !reflect.DeepEqual(actions, tc.wantActions) {
				t.Fatalf("scanOptions(%+v) = %d, %+v, %q; want %d, %+v, %q",
					tc.rest, index, actions, errKind, tc.wantIndex, tc.wantActions, tc.wantErr)
			}
		})
	}
}

func TestScanOptionsLegacyAdjustment(t *testing.T) {
	spec := OptionPolicy{
		Command:          "nice",
		ValueFlags:       []string{"-n", "--adjustment"},
		BoolFlags:        []string{"--help"},
		LegacyAdjustment: true,
	}
	dyn := arg{value: "$X", raw: "$X", static: false}
	cases := []struct {
		name        string
		rest        []arg
		wantIndex   int
		wantActions []string
		wantErr     string
	}{
		{name: "negative legacy", rest: staticArgs("-10", "cat"), wantIndex: 1},
		{name: "positive legacy", rest: staticArgs("+5", "cat"), wantIndex: 1},
		{name: "legacy before flag", rest: staticArgs("-10", "-n", "5", "cat"), wantIndex: 3},
		{name: "double dash digits is unknown flag", rest: staticArgs("--5", "cat"), wantErr: "flag"},
		{name: "long prefix is not matched", rest: staticArgs("--hel", "cat"), wantErr: "flag"},
		{name: "dynamic before legacy", rest: []arg{dyn, {value: "-10", raw: "-10", static: true}}, wantErr: "dynamic"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			index, actions, errKind := scanOptions(tc.rest, spec)
			if index != tc.wantIndex || errKind != tc.wantErr || !reflect.DeepEqual(actions, tc.wantActions) {
				t.Fatalf("scanOptions(%+v) = %d, %+v, %q; want %d, %+v, %q",
					tc.rest, index, actions, errKind, tc.wantIndex, tc.wantActions, tc.wantErr)
			}
		})
	}
	noLegacy := spec
	noLegacy.LegacyAdjustment = false
	if _, _, errKind := scanOptions(staticArgs("-10", "cat"), noLegacy); errKind != "flag" {
		t.Fatalf("scanOptions without legacy error = %q, want flag", errKind)
	}
}

func TestOptionPolicyMatchLong(t *testing.T) {
	spec := OptionPolicy{
		ValueFlags:         []string{"--output"},
		OptionalValueFlags: []string{"--preserve-env"},
		BoolFlags:          []string{"--verbose"},
		Actions:            []FlagAction{{Action: "interactive", Flags: []string{"--login"}}},
	}
	cases := []struct {
		name      string
		input     string
		wantFlag  string
		wantKind  string
		wantMatch bool
	}{
		{"exact value", "--output", "--output", "value", true},
		{"exact optional", "--preserve-env", "--preserve-env", "optional", true},
		{"exact bool", "--verbose", "--verbose", "bool", true},
		{"exact action", "--login", "--login", "action:interactive", true},
		{"unique prefix value", "--out", "--output", "value", true},
		{"unique prefix action", "--log", "--login", "action:interactive", true},
		{"unknown", "--nope", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			flag, kind, ok := spec.matchLong(tc.input)
			if flag != tc.wantFlag || kind != tc.wantKind || ok != tc.wantMatch {
				t.Fatalf("matchLong(%q) = %q, %q, %v; want %q, %q, %v",
					tc.input, flag, kind, ok, tc.wantFlag, tc.wantKind, tc.wantMatch)
			}
		})
	}
	ambiguous := OptionPolicy{
		ValueFlags: []string{"--out", "--output"},
	}
	if _, _, ok := ambiguous.matchLong("--o"); ok {
		t.Fatal("ambiguous prefix must not match")
	}
	shortOnly := OptionPolicy{BoolFlags: []string{"-n"}}
	if _, _, ok := shortOnly.matchLong("-n"); !ok {
		t.Fatal("exact short flag must match")
	}
}

func TestWrapperFlagHelpers(t *testing.T) {
	flags := []wrapperFlag{
		{Flag: "-p", Kind: "bool"},
		{Flag: "-o", Value: "/tmp/a", Kind: "value"},
		{Flag: "-o", Value: "/tmp/b", Kind: "value"},
	}
	if !hasWrapperFlag(flags, "-p") {
		t.Fatal("hasWrapperFlag(-p) = false")
	}
	if hasWrapperFlag(flags, "-o") {
		t.Fatal("hasWrapperFlag(-o) must ignore value kind")
	}
	if hasWrapperFlag(flags, "-x") {
		t.Fatal("hasWrapperFlag(-x) = true")
	}
	if value, ok := wrapperFlagValue(flags, "-o", "--output"); !ok || value != "/tmp/b" {
		t.Fatalf("wrapperFlagValue(-o) = %q, %v; want /tmp/b, true", value, ok)
	}
	if value, ok := wrapperFlagValue(flags, "-x"); ok || value != "" {
		t.Fatalf("wrapperFlagValue(-x) = %q, %v; want empty, false", value, ok)
	}
}

func unwrapTestEngine() *Engine {
	return &Engine{policy: defaultPolicy}
}

func unwrapTestEngineWith(adjust func(*WrappersPolicy)) *Engine {
	policy := *defaultPolicy
	wrappers := policy.Wrappers
	adjust(&wrappers)
	policy.Wrappers = wrappers
	return &Engine{policy: &policy}
}

func checkUnwrapped(t *testing.T, got, want unwrappedCommand) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unwrapCommand = %+v\nwant = %+v", got, want)
	}
}

func testWrapperExec(index int, argv0 string, ctx CommandContext) CommandExecutable {
	return CommandExecutable{ArgvIndex: index, Argv0: argv0, Role: ExecRoleWrapper, Context: ctx}
}

func testCommandExec(index int, argv0 string, ctx CommandContext) CommandExecutable {
	return CommandExecutable{ArgvIndex: index, Argv0: argv0, Role: ExecRoleCommand, Context: ctx}
}

func TestUnwrapCommandPlainAndAssignments(t *testing.T) {
	engine := unwrapTestEngine()
	base := engine.baseCommandContext()
	t.Run("plain", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"cat", "/etc/hosts"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective:   []string{"cat", "/etc/hosts"},
			Context:     base,
			Executables: []CommandExecutable{testCommandExec(0, "cat", base)},
		})
	})
	t.Run("absolute wrapper unwraps by base", func(t *testing.T) {
		sudoCtx := base
		sudoCtx.Sudo = true
		sudoCtx.User = "root"
		sudoCtx.PathMode = "sudo"
		got := engine.unwrapCommand([]string{"/usr/bin/sudo", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   sudoCtx,
			Executables: []CommandExecutable{
				testWrapperExec(0, "/usr/bin/sudo", base),
				testCommandExec(1, "cat", sudoCtx),
			},
		})
	})
	t.Run("leading assignments stripped", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"LANG=C", "FOO=bar", "cat", "-n"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective:   []string{"cat", "-n"},
			Context:     base,
			Executables: []CommandExecutable{testCommandExec(2, "cat", base)},
		})
	})
	t.Run("unsafe PATH assignment sets ambiguous", func(t *testing.T) {
		ctx := base
		ctx.PathAmbiguous = true
		got := engine.unwrapCommand([]string{"PATH=/tmp", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context: ctx,
			Reasons: []string{"forbidden-env-assignment: PATH"},
		})
	})
	t.Run("unsafe LD_PRELOAD assignment", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"LD_PRELOAD=/x.so", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context: base,
			Reasons: []string{"forbidden-env-assignment: LD_PRELOAD"},
		})
	})
	t.Run("only assignment", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"FOO=bar"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context: base,
			Reasons: []string{"no-command"},
		})
	})
	t.Run("empty argv", func(t *testing.T) {
		got := engine.unwrapCommand([]string{}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context: base,
			Reasons: []string{"no-command"},
		})
	})
	t.Run("nil argv", func(t *testing.T) {
		got := engine.unwrapCommand(nil, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context: base,
			Reasons: []string{"no-command"},
		})
	})
	t.Run("assignment after wrapper returns forbidden", func(t *testing.T) {
		ctx := base
		ctx.PathAmbiguous = true
		got := engine.unwrapCommand([]string{"env", "PATH=/tmp", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     ctx,
			Reasons:     []string{"forbidden-env-assignment: PATH"},
			Executables: []CommandExecutable{testWrapperExec(0, "env", base)},
		})
	})
	t.Run("safe assignment after wrapper stripped", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"env", "LANG=C", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   base,
			Executables: []CommandExecutable{
				testWrapperExec(0, "env", base),
				testCommandExec(2, "cat", base),
			},
		})
	})
}

func TestUnwrapCommandRejections(t *testing.T) {
	engine := unwrapTestEngine()
	base := engine.baseCommandContext()
	cases := []struct {
		name string
		argv []string
		want unwrappedCommand
	}{
		{
			name: "shell name let",
			argv: []string{"let", "x=1"},
			want: unwrappedCommand{Context: base, Reasons: []string{"shell-name: let"}},
		},
		{
			name: "shell name command",
			argv: []string{"command", "-p", "cat"},
			want: unwrappedCommand{Context: base, Reasons: []string{"shell-name: command"}},
		},
		{
			name: "shell name time",
			argv: []string{"time", "cat"},
			want: unwrappedCommand{Context: base, Reasons: []string{"shell-name: time"}},
		},
		{
			name: "shell name builtin",
			argv: []string{"builtin", "cat"},
			want: unwrappedCommand{Context: base, Reasons: []string{"shell-name: builtin"}},
		},
		{
			name: "shell name exec",
			argv: []string{"exec", "cat"},
			want: unwrappedCommand{Context: base, Reasons: []string{"shell-name: exec"}},
		},
		{
			name: "absolute shell name bypasses bare check",
			argv: []string{"/bin/let", "x=1"},
			want: unwrappedCommand{
				Effective:   []string{"/bin/let", "x=1"},
				Context:     base,
				Executables: []CommandExecutable{testCommandExec(0, "/bin/let", base)},
			},
		},
		{
			name: "script shell",
			argv: []string{"bash", "-c", "echo hi"},
			want: unwrappedCommand{Context: base, Reasons: []string{"script-shell: bash"}},
		},
		{
			name: "absolute script shell",
			argv: []string{"/bin/bash", "-c", "echo"},
			want: unwrappedCommand{Context: base, Reasons: []string{"script-shell: bash"}},
		},
		{
			name: "script interpreter",
			argv: []string{"awk", "{print}"},
			want: unwrappedCommand{Context: base, Reasons: []string{"script-interpreter: awk"}},
		},
		{
			name: "interpreter prefix",
			argv: []string{"python3.11", "x"},
			want: unwrappedCommand{Context: base, Reasons: []string{"script-interpreter: python3.11"}},
		},
		{
			name: "loader",
			argv: []string{"ld.so", "x"},
			want: unwrappedCommand{Context: base, Reasons: []string{"loader: ld.so"}},
		},
		{
			name: "absolute loader",
			argv: []string{"/lib64/ld-linux-x86-64.so.2", "payload"},
			want: unwrappedCommand{Context: base, Reasons: []string{"loader: ld-linux-x86-64.so.2"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := engine.unwrapCommand(tc.argv, "/home/ops")
			checkUnwrapped(t, got, tc.want)
		})
	}
}

func TestUnwrapCommandDepthLimit(t *testing.T) {
	engine := unwrapTestEngineWith(func(w *WrappersPolicy) { w.MaxDepth = 0 })
	base := engine.baseCommandContext()
	got := engine.unwrapCommand([]string{"cat"}, "/home/ops")
	checkUnwrapped(t, got, unwrappedCommand{
		Effective:   []string{"cat"},
		Context:     base,
		Executables: []CommandExecutable{testCommandExec(0, "cat", base)},
	})
	sudoCtx := base
	sudoCtx.Sudo = true
	sudoCtx.User = "root"
	sudoCtx.PathMode = "sudo"
	got = engine.unwrapCommand([]string{"sudo", "cat"}, "/home/ops")
	checkUnwrapped(t, got, unwrappedCommand{
		Context:     sudoCtx,
		Reasons:     []string{"wrapper-depth"},
		Executables: []CommandExecutable{testWrapperExec(0, "sudo", base)},
	})
	engine1 := unwrapTestEngineWith(func(w *WrappersPolicy) { w.MaxDepth = 1 })
	base1 := engine1.baseCommandContext()
	sudoCtx1 := base1
	sudoCtx1.Sudo = true
	sudoCtx1.User = "root"
	sudoCtx1.PathMode = "sudo"
	got = engine1.unwrapCommand([]string{"sudo", "sudo", "cat"}, "/home/ops")
	checkUnwrapped(t, got, unwrappedCommand{
		Context: sudoCtx1,
		Reasons: []string{"wrapper-depth"},
		Executables: []CommandExecutable{
			testWrapperExec(0, "sudo", base1),
			testWrapperExec(1, "sudo", sudoCtx1),
		},
	})
}

func TestUnwrapCommandWrapperErrors(t *testing.T) {
	engine := unwrapTestEngine()
	base := engine.baseCommandContext()
	cases := []struct {
		name   string
		argv   []string
		reason string
	}{
		{"sudo missing value", []string{"sudo", "-u"}, "wrapper-sudo-value"},
		{"sudo unknown flag", []string{"sudo", "--unknown", "cat"}, "wrapper-sudo-flag"},
		{"sudo interactive short", []string{"sudo", "-i"}, "wrapper-sudo-interactive"},
		{"sudo interactive short s", []string{"sudo", "-s"}, "wrapper-sudo-interactive"},
		{"sudo interactive long", []string{"sudo", "--login"}, "wrapper-sudo-interactive"},
		{"sudo edit short", []string{"sudo", "-e"}, "wrapper-sudo-edit"},
		{"sudo edit long", []string{"sudo", "--edit"}, "wrapper-sudo-edit"},
		{"env split action", []string{"env", "-S", "cat"}, "wrapper-env-split"},
		{"env unknown flag", []string{"env", "--unknown", "cat"}, "wrapper-env-flag"},
		{"nice missing value", []string{"nice", "-n"}, "wrapper-nice-value"},
		{"nice unknown flag", []string{"nice", "--unknown", "cat"}, "wrapper-nice-flag"},
		{"timeout missing value", []string{"timeout", "-s"}, "wrapper-timeout-value"},
		{"timeout unknown flag", []string{"timeout", "--unknown", "5", "cat"}, "wrapper-timeout-flag"},
		{"command unknown flag", []string{"/usr/bin/command", "--unknown", "cat"}, "wrapper-command-flag"},
		{"exec unknown flag", []string{"/bin/exec", "--unknown"}, "wrapper-exec-flag"},
		{"builtin unknown flag", []string{"/bin/builtin", "--unknown"}, "wrapper-builtin-flag"},
		{"busybox unknown flag", []string{"busybox", "--unknown"}, "wrapper-busybox-flag"},
		{"nohup unknown flag", []string{"nohup", "--unknown"}, "wrapper-nohup-flag"},
		{"setsid unknown flag", []string{"setsid", "--unknown", "cat"}, "wrapper-setsid-flag"},
		{"stdbuf missing value", []string{"stdbuf", "-o"}, "wrapper-stdbuf-value"},
		{"ionice missing value", []string{"ionice", "-c"}, "wrapper-ionice-value"},
		{"time missing value", []string{"/usr/bin/time", "-f"}, "wrapper-time-value"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := engine.unwrapCommand(tc.argv, "/home/ops")
			checkUnwrapped(t, got, unwrappedCommand{
				Context:     base,
				Reasons:     []string{tc.reason},
				Executables: []CommandExecutable{testWrapperExec(0, tc.argv[0], base)},
			})
		})
	}
}

func TestUnwrapCommandActionsAndLookup(t *testing.T) {
	engine := unwrapTestEngine()
	base := engine.baseCommandContext()
	t.Run("sudo background", func(t *testing.T) {
		sudoCtx := base
		sudoCtx.Sudo = true
		sudoCtx.User = "root"
		sudoCtx.Background = true
		sudoCtx.PathMode = "sudo"
		got := engine.unwrapCommand([]string{"sudo", "-b", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   sudoCtx,
			Executables: []CommandExecutable{
				testWrapperExec(0, "sudo", base),
				testCommandExec(2, "cat", sudoCtx),
			},
		})
	})
	t.Run("command lookup short", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"/usr/bin/command", "-v", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     base,
			Lookup:      true,
			Executables: []CommandExecutable{testWrapperExec(0, "/usr/bin/command", base)},
		})
	})
	t.Run("command lookup long", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"/usr/bin/command", "-V", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     base,
			Lookup:      true,
			Executables: []CommandExecutable{testWrapperExec(0, "/usr/bin/command", base)},
		})
	})
	t.Run("command -p default path", func(t *testing.T) {
		cmdCtx := base
		cmdCtx.PathMode = "default"
		got := engine.unwrapCommand([]string{"/usr/bin/command", "-p", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   cmdCtx,
			Executables: []CommandExecutable{
				testWrapperExec(0, "/usr/bin/command", base),
				testCommandExec(2, "cat", cmdCtx),
			},
		})
	})
	t.Run("command without -p", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"/usr/bin/command", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   base,
			Executables: []CommandExecutable{
				testWrapperExec(0, "/usr/bin/command", base),
				testCommandExec(1, "cat", base),
			},
		})
	})
}

func TestUnwrapCommandCustomActionBranches(t *testing.T) {
	t.Run("env unknown action", func(t *testing.T) {
		engine := unwrapTestEngineWith(func(w *WrappersPolicy) {
			w.Env = OptionPolicy{Command: "env", Actions: []FlagAction{{Action: "weird", Flags: []string{"-w"}}}}
		})
		base := engine.baseCommandContext()
		got := engine.unwrapCommand([]string{"env", "-w", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     base,
			Reasons:     []string{"wrapper-env-flag"},
			Executables: []CommandExecutable{testWrapperExec(0, "env", base)},
		})
	})
	t.Run("sudo unknown action", func(t *testing.T) {
		engine := unwrapTestEngineWith(func(w *WrappersPolicy) {
			w.Sudo = OptionPolicy{Command: "sudo", Actions: []FlagAction{{Action: "mutate", Flags: []string{"-m"}}}}
		})
		base := engine.baseCommandContext()
		got := engine.unwrapCommand([]string{"sudo", "-m", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     base,
			Reasons:     []string{"wrapper-sudo-flag"},
			Executables: []CommandExecutable{testWrapperExec(0, "sudo", base)},
		})
	})
	t.Run("sudo lookup action", func(t *testing.T) {
		engine := unwrapTestEngineWith(func(w *WrappersPolicy) {
			w.Sudo = OptionPolicy{Command: "sudo", Actions: []FlagAction{{Action: "lookup", Flags: []string{"-l"}}}}
		})
		base := engine.baseCommandContext()
		got := engine.unwrapCommand([]string{"sudo", "-l", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     base,
			Lookup:      true,
			Executables: []CommandExecutable{testWrapperExec(0, "sudo", base)},
		})
	})
	t.Run("command unknown action", func(t *testing.T) {
		engine := unwrapTestEngineWith(func(w *WrappersPolicy) {
			w.Command = OptionPolicy{Command: "command", Actions: []FlagAction{{Action: "mutate", Flags: []string{"-m"}}}}
		})
		base := engine.baseCommandContext()
		got := engine.unwrapCommand([]string{"/usr/bin/command", "-m", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     base,
			Reasons:     []string{"wrapper-command-flag"},
			Executables: []CommandExecutable{testWrapperExec(0, "/usr/bin/command", base)},
		})
	})
	t.Run("generic action branches", func(t *testing.T) {
		engine := unwrapTestEngineWith(func(w *WrappersPolicy) {
			w.Nice = OptionPolicy{Command: "nice", Actions: []FlagAction{
				{Action: "mutate", Flags: []string{"-m"}},
				{Action: "weird", Flags: []string{"-w"}},
			}}
		})
		base := engine.baseCommandContext()
		for _, argv := range [][]string{{"nice", "-m", "cat"}, {"nice", "-w", "cat"}} {
			got := engine.unwrapCommand(argv, "/home/ops")
			checkUnwrapped(t, got, unwrappedCommand{
				Context:     base,
				Reasons:     []string{"wrapper-nice-flag"},
				Executables: []CommandExecutable{testWrapperExec(0, "nice", base)},
			})
		}
	})
	t.Run("exec -c bool clears env", func(t *testing.T) {
		engine := unwrapTestEngineWith(func(w *WrappersPolicy) {
			w.Exec = OptionPolicy{Command: "exec", BoolFlags: []string{"-c"}}
		})
		base := engine.baseCommandContext()
		ctx := base
		ctx.EnvCleared = true
		ctx.PathMode = "default"
		got := engine.unwrapCommand([]string{"/bin/exec", "-c", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   ctx,
			Executables: []CommandExecutable{
				testWrapperExec(0, "/bin/exec", base),
				testCommandExec(2, "cat", ctx),
			},
		})
	})
	t.Run("exec -c value does not clear env", func(t *testing.T) {
		engine := unwrapTestEngineWith(func(w *WrappersPolicy) {
			w.Exec = OptionPolicy{Command: "exec", ValueFlags: []string{"-c"}}
		})
		base := engine.baseCommandContext()
		got := engine.unwrapCommand([]string{"/bin/exec", "-c", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     base,
			Reasons:     []string{"wrapper-exec-no-command"},
			Executables: []CommandExecutable{testWrapperExec(0, "/bin/exec", base)},
		})
	})
}

func TestUnwrapCommandSudoContext(t *testing.T) {
	engine := unwrapTestEngine()
	base := engine.baseCommandContext()
	t.Run("full flags", func(t *testing.T) {
		ctx := base
		ctx.Sudo = true
		ctx.User = "root"
		ctx.Group = "wheel"
		ctx.PreserveEnv = true
		ctx.PathMode = "ops"
		got := engine.unwrapCommand([]string{"sudo", "-u", "root", "-g", "wheel", "-E", "cat", "/etc/hosts"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat", "/etc/hosts"},
			Context:   ctx,
			Executables: []CommandExecutable{
				testWrapperExec(0, "sudo", base),
				testCommandExec(6, "cat", ctx),
			},
		})
	})
	t.Run("default path mode becomes sudo", func(t *testing.T) {
		ctx := base
		ctx.Sudo = true
		ctx.User = "root"
		ctx.PathMode = "sudo"
		got := engine.unwrapCommand([]string{"sudo", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   ctx,
			Executables: []CommandExecutable{
				testWrapperExec(0, "sudo", base),
				testCommandExec(1, "cat", ctx),
			},
		})
	})
	preserveCases := []struct {
		name             string
		argv             []string
		wantPreserve     bool
		wantPathMode     string
		wantCommandIndex int
	}{
		{"bool -E", []string{"sudo", "-E", "cat"}, true, "ops", 2},
		{"optional bare", []string{"sudo", "--preserve-env", "cat"}, true, "ops", 2},
		{"optional path", []string{"sudo", "--preserve-env=PATH", "cat"}, true, "ops", 2},
		{"optional list", []string{"sudo", "--preserve-env=HOME,PATH", "cat"}, true, "ops", 2},
		{"optional other", []string{"sudo", "--preserve-env=HOME", "cat"}, false, "sudo", 2},
	}
	for _, tc := range preserveCases {
		t.Run("preserve "+tc.name, func(t *testing.T) {
			ctx := base
			ctx.Sudo = true
			ctx.User = "root"
			ctx.PreserveEnv = tc.wantPreserve
			ctx.PathMode = tc.wantPathMode
			got := engine.unwrapCommand(tc.argv, "/home/ops")
			checkUnwrapped(t, got, unwrappedCommand{
				Effective: []string{"cat"},
				Context:   ctx,
				Executables: []CommandExecutable{
					testWrapperExec(0, "sudo", base),
					testCommandExec(tc.wantCommandIndex, "cat", ctx),
				},
			})
		})
	}
	t.Run("chroot", func(t *testing.T) {
		ctx := base
		ctx.Sudo = true
		ctx.User = "root"
		ctx.Chroot = "/mnt"
		ctx.PathMode = "sudo"
		got := engine.unwrapCommand([]string{"sudo", "-R", "/mnt", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   ctx,
			Executables: []CommandExecutable{
				testWrapperExec(0, "sudo", base),
				testCommandExec(3, "cat", ctx),
			},
		})
	})
	errorCases := []struct {
		name   string
		argv   []string
		reason string
	}{
		{"empty user", []string{"sudo", "-u", "", "cat"}, "wrapper-sudo-user"},
		{"dash user", []string{"sudo", "-u", "-n", "cat"}, "wrapper-sudo-user"},
		{"empty group", []string{"sudo", "-g", "", "cat"}, "wrapper-sudo-group"},
		{"dash group", []string{"sudo", "-g", "-x", "cat"}, "wrapper-sudo-group"},
		{"empty chdir", []string{"sudo", "-D", "", "cat"}, "wrapper-chdir-empty"},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := base
			ctx.Sudo = true
			ctx.User = "root"
			got := engine.unwrapCommand(tc.argv, "/home/ops")
			checkUnwrapped(t, got, unwrappedCommand{
				Context:     ctx,
				Reasons:     []string{tc.reason},
				Executables: []CommandExecutable{testWrapperExec(0, "sudo", base)},
			})
		})
	}
}

func TestUnwrapCommandWorkingDirectory(t *testing.T) {
	engine := unwrapTestEngine()
	base := engine.baseCommandContext()
	t.Run("sudo relative cwd without target", func(t *testing.T) {
		ctx := base
		ctx.Sudo = true
		ctx.User = "root"
		ctx.CwdRelative = "rel"
		got := engine.unwrapCommand([]string{"sudo", "-D", "rel", "cat"}, "")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     ctx,
			Reasons:     []string{"relative-cwd-unknown"},
			Executables: []CommandExecutable{testWrapperExec(0, "sudo", base)},
			NeedsCwd:    true,
		})
	})
	t.Run("sudo relative cwd with target", func(t *testing.T) {
		ctx := base
		ctx.Sudo = true
		ctx.User = "root"
		ctx.Cwd = "/home/ops/rel"
		ctx.PathMode = "sudo"
		got := engine.unwrapCommand([]string{"sudo", "-D", "rel", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   ctx,
			Executables: []CommandExecutable{
				testWrapperExec(0, "sudo", base),
				testCommandExec(3, "cat", ctx),
			},
		})
	})
	t.Run("sudo absolute cwd", func(t *testing.T) {
		ctx := base
		ctx.Sudo = true
		ctx.User = "root"
		ctx.Cwd = "/tmp/x"
		ctx.PathMode = "sudo"
		got := engine.unwrapCommand([]string{"sudo", "-D", "/tmp/x", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   ctx,
			Executables: []CommandExecutable{
				testWrapperExec(0, "sudo", base),
				testCommandExec(3, "cat", ctx),
			},
		})
	})
	t.Run("env relative cwd without target", func(t *testing.T) {
		ctx := base
		ctx.CwdRelative = "rel"
		got := engine.unwrapCommand([]string{"env", "-C", "rel", "cat"}, "")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     ctx,
			Reasons:     []string{"relative-cwd-unknown"},
			Executables: []CommandExecutable{testWrapperExec(0, "env", base)},
			NeedsCwd:    true,
		})
	})
	t.Run("env relative cwd with target", func(t *testing.T) {
		ctx := base
		ctx.Cwd = "/home/ops/rel"
		got := engine.unwrapCommand([]string{"env", "-C", "rel", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   ctx,
			Executables: []CommandExecutable{
				testWrapperExec(0, "env", base),
				testCommandExec(3, "cat", ctx),
			},
		})
	})
	t.Run("env absolute cwd", func(t *testing.T) {
		ctx := base
		ctx.Cwd = "/tmp"
		got := engine.unwrapCommand([]string{"env", "-C", "/tmp", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   ctx,
			Executables: []CommandExecutable{
				testWrapperExec(0, "env", base),
				testCommandExec(3, "cat", ctx),
			},
		})
	})
	t.Run("env long chdir", func(t *testing.T) {
		ctx := base
		ctx.Cwd = "/tmp"
		got := engine.unwrapCommand([]string{"env", "--chdir", "/tmp", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   ctx,
			Executables: []CommandExecutable{
				testWrapperExec(0, "env", base),
				testCommandExec(3, "cat", ctx),
			},
		})
	})
	t.Run("nested cwd contexts", func(t *testing.T) {
		envCtx := base
		envCtx.Cwd = "/tmp"
		sudoCtx := envCtx
		sudoCtx.Sudo = true
		sudoCtx.User = "root"
		sudoCtx.Cwd = "/tmp/sub"
		sudoCtx.PathMode = "sudo"
		got := engine.unwrapCommand([]string{"env", "-C", "/tmp", "sudo", "-D", "sub", "cat"}, "")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   sudoCtx,
			Executables: []CommandExecutable{
				testWrapperExec(0, "env", base),
				testWrapperExec(3, "sudo", envCtx),
				testCommandExec(6, "cat", sudoCtx),
			},
		})
	})
}

func TestUnwrapCommandEnvContext(t *testing.T) {
	engine := unwrapTestEngine()
	base := engine.baseCommandContext()
	t.Run("unset non PATH", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"env", "-u", "FOO", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   base,
			Executables: []CommandExecutable{
				testWrapperExec(0, "env", base),
				testCommandExec(3, "cat", base),
			},
		})
	})
	t.Run("unset PATH ambiguous", func(t *testing.T) {
		ctx := base
		ctx.PathAmbiguous = true
		got := engine.unwrapCommand([]string{"env", "-u", "PATH", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     ctx,
			Reasons:     []string{"env-path-ambiguous"},
			Executables: []CommandExecutable{testWrapperExec(0, "env", base)},
		})
	})
	t.Run("long unset PATH ambiguous", func(t *testing.T) {
		ctx := base
		ctx.PathAmbiguous = true
		got := engine.unwrapCommand([]string{"env", "--unset", "PATH", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     ctx,
			Reasons:     []string{"env-path-ambiguous"},
			Executables: []CommandExecutable{testWrapperExec(0, "env", base)},
		})
	})
	t.Run("ignore environment", func(t *testing.T) {
		ctx := base
		ctx.EnvCleared = true
		ctx.PathMode = "default"
		got := engine.unwrapCommand([]string{"env", "-i", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   ctx,
			Executables: []CommandExecutable{
				testWrapperExec(0, "env", base),
				testCommandExec(2, "cat", ctx),
			},
		})
	})
	t.Run("long ignore environment", func(t *testing.T) {
		ctx := base
		ctx.EnvCleared = true
		ctx.PathMode = "default"
		got := engine.unwrapCommand([]string{"env", "--ignore-environment", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   ctx,
			Executables: []CommandExecutable{
				testWrapperExec(0, "env", base),
				testCommandExec(2, "cat", ctx),
			},
		})
	})
	t.Run("ignore then unset PATH", func(t *testing.T) {
		ctx := base
		ctx.EnvCleared = true
		ctx.PathMode = "default"
		ctx.PathAmbiguous = true
		got := engine.unwrapCommand([]string{"env", "-i", "-u", "PATH", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     ctx,
			Reasons:     []string{"env-path-ambiguous"},
			Executables: []CommandExecutable{testWrapperExec(0, "env", base)},
		})
	})
	t.Run("unset PATH before ignore", func(t *testing.T) {
		ctx := base
		ctx.PathAmbiguous = true
		got := engine.unwrapCommand([]string{"env", "-u", "PATH", "-i", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     ctx,
			Reasons:     []string{"env-path-ambiguous"},
			Executables: []CommandExecutable{testWrapperExec(0, "env", base)},
		})
	})
}

func TestUnwrapCommandTimeContext(t *testing.T) {
	engine := unwrapTestEngine()
	base := engine.baseCommandContext()
	t.Run("output side write", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"/usr/bin/time", "-o", "/tmp/timing", "cat", "/etc/hosts"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat", "/etc/hosts"},
			Context:   base,
			SideWrites: []sideWrite{
				{path: "/tmp/timing", ctx: base},
			},
			Executables: []CommandExecutable{
				testWrapperExec(0, "/usr/bin/time", base),
				testCommandExec(3, "cat", base),
			},
		})
	})
	t.Run("long output equals", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"/usr/bin/time", "--output=/tmp/t", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   base,
			SideWrites: []sideWrite{
				{path: "/tmp/t", ctx: base},
			},
			Executables: []CommandExecutable{
				testWrapperExec(0, "/usr/bin/time", base),
				testCommandExec(2, "cat", base),
			},
		})
	})
	t.Run("last output wins", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"/usr/bin/time", "-o", "/tmp/./a", "-o", "/tmp/b", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   base,
			SideWrites: []sideWrite{
				{path: "/tmp/b", ctx: base},
			},
			Executables: []CommandExecutable{
				testWrapperExec(0, "/usr/bin/time", base),
				testCommandExec(5, "cat", base),
			},
		})
	})
	t.Run("relative output resolved", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"/usr/bin/time", "-o", "rel", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   base,
			SideWrites: []sideWrite{
				{path: "/home/ops/rel", ctx: base},
			},
			Executables: []CommandExecutable{
				testWrapperExec(0, "/usr/bin/time", base),
				testCommandExec(3, "cat", base),
			},
		})
	})
	t.Run("empty output", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"/usr/bin/time", "-o", "", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     base,
			Reasons:     []string{"wrapper-time-output-empty"},
			Executables: []CommandExecutable{testWrapperExec(0, "/usr/bin/time", base)},
		})
	})
	t.Run("relative output unknown cwd", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"/usr/bin/time", "-o", "rel", "cat"}, "")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     base,
			Reasons:     []string{"relative-path-unknown-cwd"},
			NeedsCwd:    true,
			Executables: []CommandExecutable{testWrapperExec(0, "/usr/bin/time", base)},
		})
	})
	t.Run("dotdot output", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"/usr/bin/time", "-o", "../x", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     base,
			Reasons:     []string{"write-path-dotdot"},
			Executables: []CommandExecutable{testWrapperExec(0, "/usr/bin/time", base)},
		})
	})
	t.Run("without output flag", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"/usr/bin/time", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   base,
			Executables: []CommandExecutable{
				testWrapperExec(0, "/usr/bin/time", base),
				testCommandExec(1, "cat", base),
			},
		})
	})
	t.Run("no command", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"/usr/bin/time"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     base,
			Reasons:     []string{"wrapper-time-no-command"},
			Executables: []CommandExecutable{testWrapperExec(0, "/usr/bin/time", base)},
		})
	})
}

func TestUnwrapCommandTimeout(t *testing.T) {
	engine := unwrapTestEngine()
	base := engine.baseCommandContext()
	t.Run("duration consumed", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"timeout", "5", "cat", "/etc/hosts"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat", "/etc/hosts"},
			Context:   base,
			Executables: []CommandExecutable{
				testWrapperExec(0, "timeout", base),
				testCommandExec(2, "cat", base),
			},
		})
	})
	t.Run("signal flag before duration", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"timeout", "-s", "KILL", "5", "cat"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Effective: []string{"cat"},
			Context:   base,
			Executables: []CommandExecutable{
				testWrapperExec(0, "timeout", base),
				testCommandExec(4, "cat", base),
			},
		})
	})
	durationErrors := []struct {
		name string
		argv []string
	}{
		{"no arguments", []string{"timeout"}},
		{"empty duration", []string{"timeout", "", "cat"}},
		{"dash duration after separator", []string{"timeout", "--", "-1", "cat"}},
	}
	for _, tc := range durationErrors {
		t.Run(tc.name, func(t *testing.T) {
			got := engine.unwrapCommand(tc.argv, "/home/ops")
			checkUnwrapped(t, got, unwrappedCommand{
				Context:     base,
				Reasons:     []string{"wrapper-timeout-duration"},
				Executables: []CommandExecutable{testWrapperExec(0, "timeout", base)},
			})
		})
	}
	t.Run("no command after duration", func(t *testing.T) {
		got := engine.unwrapCommand([]string{"timeout", "5"}, "/home/ops")
		checkUnwrapped(t, got, unwrappedCommand{
			Context:     base,
			Reasons:     []string{"wrapper-timeout-no-command"},
			Executables: []CommandExecutable{testWrapperExec(0, "timeout", base)},
		})
	})
}

func TestUnwrapCommandNoCommand(t *testing.T) {
	engine := unwrapTestEngine()
	base := engine.baseCommandContext()
	sudoCtx := base
	sudoCtx.Sudo = true
	sudoCtx.User = "root"
	sudoCtx.PathMode = "sudo"
	envClearedCtx := base
	envClearedCtx.EnvCleared = true
	envClearedCtx.PathMode = "default"
	cases := []struct {
		name string
		argv []string
		want unwrappedCommand
	}{
		{
			name: "sudo",
			argv: []string{"sudo"},
			want: unwrappedCommand{
				Context:     sudoCtx,
				Reasons:     []string{"wrapper-sudo-no-command"},
				Executables: []CommandExecutable{testWrapperExec(0, "sudo", base)},
			},
		},
		{
			name: "sudo bool flag",
			argv: []string{"sudo", "-n"},
			want: unwrappedCommand{
				Context:     sudoCtx,
				Reasons:     []string{"wrapper-sudo-no-command"},
				Executables: []CommandExecutable{testWrapperExec(0, "sudo", base)},
			},
		},
		{
			name: "env",
			argv: []string{"env"},
			want: unwrappedCommand{
				Context:     base,
				Reasons:     []string{"wrapper-env-no-command"},
				Executables: []CommandExecutable{testWrapperExec(0, "env", base)},
			},
		},
		{
			name: "env -i",
			argv: []string{"env", "-i"},
			want: unwrappedCommand{
				Context:     envClearedCtx,
				Reasons:     []string{"wrapper-env-no-command"},
				Executables: []CommandExecutable{testWrapperExec(0, "env", base)},
			},
		},
		{
			name: "nice",
			argv: []string{"nice"},
			want: unwrappedCommand{
				Context:     base,
				Reasons:     []string{"wrapper-nice-no-command"},
				Executables: []CommandExecutable{testWrapperExec(0, "nice", base)},
			},
		},
		{
			name: "nice with flag",
			argv: []string{"nice", "-n", "5"},
			want: unwrappedCommand{
				Context:     base,
				Reasons:     []string{"wrapper-nice-no-command"},
				Executables: []CommandExecutable{testWrapperExec(0, "nice", base)},
			},
		},
		{
			name: "nohup",
			argv: []string{"nohup"},
			want: unwrappedCommand{
				Context:     base,
				Reasons:     []string{"wrapper-nohup-no-command"},
				Executables: []CommandExecutable{testWrapperExec(0, "nohup", base)},
			},
		},
		{
			name: "setsid",
			argv: []string{"setsid"},
			want: unwrappedCommand{
				Context:     base,
				Reasons:     []string{"wrapper-setsid-no-command"},
				Executables: []CommandExecutable{testWrapperExec(0, "setsid", base)},
			},
		},
		{
			name: "stdbuf",
			argv: []string{"stdbuf"},
			want: unwrappedCommand{
				Context:     base,
				Reasons:     []string{"wrapper-stdbuf-no-command"},
				Executables: []CommandExecutable{testWrapperExec(0, "stdbuf", base)},
			},
		},
		{
			name: "stdbuf with flag",
			argv: []string{"stdbuf", "-o", "L"},
			want: unwrappedCommand{
				Context:     base,
				Reasons:     []string{"wrapper-stdbuf-no-command"},
				Executables: []CommandExecutable{testWrapperExec(0, "stdbuf", base)},
			},
		},
		{
			name: "ionice",
			argv: []string{"ionice"},
			want: unwrappedCommand{
				Context:     base,
				Reasons:     []string{"wrapper-ionice-no-command"},
				Executables: []CommandExecutable{testWrapperExec(0, "ionice", base)},
			},
		},
		{
			name: "exec",
			argv: []string{"/bin/exec"},
			want: unwrappedCommand{
				Context:     base,
				Reasons:     []string{"wrapper-exec-no-command"},
				Executables: []CommandExecutable{testWrapperExec(0, "/bin/exec", base)},
			},
		},
		{
			name: "busybox",
			argv: []string{"busybox"},
			want: unwrappedCommand{
				Context:     base,
				Reasons:     []string{"wrapper-busybox-unsupported"},
				Executables: []CommandExecutable{testWrapperExec(0, "busybox", base)},
			},
		},
		{
			name: "busybox with command",
			argv: []string{"busybox", "cat"},
			want: unwrappedCommand{
				Context:     base,
				Reasons:     []string{"wrapper-busybox-unsupported"},
				Executables: []CommandExecutable{testWrapperExec(0, "busybox", base)},
			},
		},
		{
			name: "builtin",
			argv: []string{"/bin/builtin", "cat"},
			want: unwrappedCommand{
				Context:     base,
				Reasons:     []string{"wrapper-builtin-unsupported"},
				Executables: []CommandExecutable{testWrapperExec(0, "/bin/builtin", base)},
			},
		},
		{
			name: "exec passes command",
			argv: []string{"/bin/exec", "cat"},
			want: unwrappedCommand{
				Effective: []string{"cat"},
				Context:   base,
				Executables: []CommandExecutable{
					testWrapperExec(0, "/bin/exec", base),
					testCommandExec(1, "cat", base),
				},
			},
		},
		{
			name: "sudo background no command",
			argv: []string{"sudo", "-b"},
			want: func() unwrappedCommand {
				ctx := sudoCtx
				ctx.Background = true
				return unwrappedCommand{
					Context:     ctx,
					Reasons:     []string{"wrapper-sudo-no-command"},
					Executables: []CommandExecutable{testWrapperExec(0, "sudo", base)},
				}
			}(),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := engine.unwrapCommand(tc.argv, "/home/ops")
			checkUnwrapped(t, got, tc.want)
		})
	}
}

func TestUnwrapCommandNestedStack(t *testing.T) {
	engine := unwrapTestEngine()
	base := engine.baseCommandContext()
	sudoCtx := base
	sudoCtx.Sudo = true
	sudoCtx.User = "root"
	sudoCtx.PathMode = "sudo"
	envCtx := sudoCtx
	envCtx.EnvCleared = true
	envCtx.PathMode = "default"
	got := engine.unwrapCommand(
		[]string{"sudo", "-u", "root", "env", "-i", "timeout", "5", "cat", "/etc/hosts"},
		"/home/ops",
	)
	checkUnwrapped(t, got, unwrappedCommand{
		Effective: []string{"cat", "/etc/hosts"},
		Context:   envCtx,
		Executables: []CommandExecutable{
			testWrapperExec(0, "sudo", base),
			testWrapperExec(3, "env", sudoCtx),
			testWrapperExec(5, "timeout", envCtx),
			testCommandExec(7, "cat", envCtx),
		},
	})
}
