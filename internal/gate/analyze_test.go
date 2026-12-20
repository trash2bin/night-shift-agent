// analyze_test.go: табличные тесты разбора command-argv: обёртки, цели записи и fail-closed.
package gate

import (
	"slices"
	"strings"
	"testing"
)

func targetPaths(a CommandAnalysis) []string {
	var out []string
	for _, t := range a.Targets {
		out = append(out, t.Path)
		out = append(out, t.Candidates...)
	}
	return out
}

func hasTargetPath(a CommandAnalysis, want string) bool {
	return slices.Contains(targetPaths(a), want)
}

func hasReason(a CommandAnalysis, substr string) bool {
	for _, r := range a.Reasons {
		if strings.Contains(r, substr) {
			return true
		}
	}
	return false
}

func TestAnalyzeCommandWrapAndTargets(t *testing.T) {
	cwd := "/home/ops"
	cases := []struct {
		name     string
		argv     []string
		cwd      string
		stdin    string
		wantEff  []string
		wantPath []string
		wantExec []string
		reason   string
	}{
		{
			name: "sudo tee",
			argv: []string{"sudo", "tee", "-a", "/tmp/a", "/tmp/b"},
			cwd:  cwd, stdin: "x",
			wantEff:  []string{"tee", "-a", "/tmp/a", "/tmp/b"},
			wantPath: []string{"/tmp/a", "/tmp/b"},
			wantExec: []string{"sudo", "tee"},
		},
		{
			name:     "cp -t",
			argv:     []string{"cp", "-t", "/etc/nginx", "/tmp/a.conf"},
			cwd:      cwd,
			wantPath: []string{"/etc/nginx/a.conf"},
		},
		{
			name:     "cp two operands candidates",
			argv:     []string{"cp", "/tmp/s", "/tmp/d"},
			cwd:      cwd,
			wantPath: []string{"/tmp/d", "/tmp/d/s"},
		},
		{
			name: "cp stdin",
			argv: []string{"cp", "/dev/stdin", "/tmp/out"},
			cwd:  cwd, stdin: "#!/bin/sh\nid\n",
			wantPath: []string{"/tmp/out"},
		},
		{
			name:     "mv dest and source",
			argv:     []string{"mv", "/tmp/payload", "/usr/local/bin/tool"},
			cwd:      cwd,
			wantPath: []string{"/usr/local/bin/tool", "/tmp/payload"},
		},
		{
			name:     "install executable",
			argv:     []string{"install", "-m", "755", "/tmp/data", "/tmp/tool"},
			cwd:      cwd,
			wantPath: []string{"/tmp/tool", "/tmp/tool/data"},
		},
		{
			name:     "ln candidates",
			argv:     []string{"ln", "-s", "/tmp/payload", "/usr/local/bin/tool"},
			cwd:      cwd,
			wantPath: []string{"/usr/local/bin/tool", "/usr/local/bin/tool/payload"},
		},
		{
			name:     "patch -b -o",
			argv:     []string{"patch", "-b", "-o", "/tmp/out", "-i", "/tmp/fix.diff"},
			cwd:      cwd,
			wantPath: []string{"/tmp/out"},
		},
		{
			name:     "dd of",
			argv:     []string{"dd", "if=/tmp/a", "of=/tmp/b"},
			cwd:      cwd,
			wantPath: []string{"/tmp/b"},
		},
		{
			name:     "sed in place",
			argv:     []string{"sed", "-i", "s/a/b/", "/tmp/in"},
			cwd:      cwd,
			wantPath: []string{"/tmp/in"},
		},
		{
			name:     "sort output",
			argv:     []string{"sort", "-o", "/tmp/out", "/tmp/in"},
			cwd:      cwd,
			wantPath: []string{"/tmp/out"},
		},
		{
			name:     "rm",
			argv:     []string{"rm", "-f", "/tmp/x"},
			cwd:      cwd,
			wantPath: []string{"/tmp/x"},
		},
		{
			name:     "chmod exec",
			argv:     []string{"chmod", "+x", "/tmp/x"},
			cwd:      cwd,
			wantPath: []string{"/tmp/x"},
		},
		{
			name:     "chown",
			argv:     []string{"chown", "root:root", "/tmp/x"},
			cwd:      cwd,
			wantPath: []string{"/tmp/x"},
		},
		{
			name:     "time -o wrapper",
			argv:     []string{"/usr/bin/time", "-o", "/tmp/time.log", "/bin/true"},
			cwd:      cwd,
			wantPath: []string{"/tmp/time.log"},
			wantExec: []string{"/usr/bin/time", "/bin/true"},
		},
		{
			name:     "relative path with cwd",
			argv:     []string{"tee", "notes.txt"},
			cwd:      cwd,
			wantPath: []string{"/home/ops/notes.txt"},
		},
		{
			name:   "relative path no cwd fail closed",
			argv:   []string{"tee", "notes.txt"},
			cwd:    "",
			reason: "relative-path-unknown-cwd",
		},
		{
			name:   "dotdot fail closed",
			argv:   []string{"tee", "/tmp/../etc/x"},
			cwd:    cwd,
			reason: "write-path-dotdot",
		},
		{
			name:   "sed w fail closed",
			argv:   []string{"sed", "-e", "w /tmp/x", "/tmp/in"},
			cwd:    cwd,
			reason: "sed:",
		},
		{
			name:   "sed exec fail closed",
			argv:   []string{"sed", "-e", "1e id", "/etc/hosts"},
			cwd:    cwd,
			reason: "exec",
		},
		{
			name:   "sed script file fail closed",
			argv:   []string{"sed", "-f", "/tmp/s.sed", "/tmp/in"},
			cwd:    cwd,
			reason: "sed -f",
		},
		{
			name:   "patch without output fail closed",
			argv:   []string{"patch", "-p1", "-i", "/tmp/fix.diff"},
			cwd:    cwd,
			reason: "patch",
		},
		{
			name:   "awk interpreter",
			argv:   []string{"awk", `BEGIN{system("id")}`},
			cwd:    cwd,
			reason: "script-interpreter",
		},
		{
			name:   "loader",
			argv:   []string{"/lib64/ld-linux-x86-64.so.2", "/tmp/payload"},
			cwd:    cwd,
			reason: "loader",
		},
		{
			name:   "let shell name",
			argv:   []string{"let", "x[$(id)]=1"},
			cwd:    cwd,
			reason: "shell-name",
		},
		{
			name:   "declare shell name",
			argv:   []string{"declare", "-a", "a[$(id)]=1"},
			cwd:    cwd,
			reason: "shell-name",
		},
		{
			name:   "printf -v shell name",
			argv:   []string{"printf", "-v", "a[$(id)]", "x"},
			cwd:    cwd,
			reason: "shell-name",
		},
		{
			name:   "bare time rejected",
			argv:   []string{"time", "-o", "/tmp/x", "/bin/true"},
			cwd:    cwd,
			reason: "shell-name",
		},
		{
			name:   "bare command rejected",
			argv:   []string{"command", "-p", "/bin/true"},
			cwd:    cwd,
			reason: "shell-name",
		},
		{
			name:   "env unset PATH",
			argv:   []string{"env", "-u", "PATH", "tee", "/tmp/x"},
			cwd:    cwd,
			reason: "env-path-ambiguous",
		},
		{
			name:   "sudo PATH assignment",
			argv:   []string{"sudo", "PATH=/tmp", "/bin/true"},
			cwd:    cwd,
			reason: "forbidden-env-assignment",
		},
		{
			name:   "sudo -u context",
			argv:   []string{"sudo", "-n", "-u", "postgres", "tee", "/tmp/x"},
			cwd:    cwd,
			reason: "",
		},
		{
			name: "sudo -E context",
			argv: []string{"sudo", "-E", "-n", "/bin/true"},
			cwd:  cwd,
		},
		{
			name: "env -i default path",
			argv: []string{"env", "-i", "/bin/true"},
			cwd:  cwd,
		},
		{
			name: "command -p absolute wrapper?",
			argv: []string{"/usr/bin/env", "-C", "/tmp", "/bin/true"},
			cwd:  cwd,
		},
		{
			name:   "opaque tar",
			argv:   []string{"tar", "-xf", "/tmp/a.tar"},
			cwd:    cwd,
			reason: "opaque-writer",
		},
		{
			name:   "find exec opaque",
			argv:   []string{"find", "/etc", "-exec", "cat", "{}", ";"},
			cwd:    cwd,
			reason: "opaque-writer",
		},
		{
			name:   "curl output opaque",
			argv:   []string{"curl", "-s", "-o", "/tmp/x", "http://127.0.0.1/"},
			cwd:    cwd,
			reason: "opaque-writer",
		},
		{
			name: "unknown command no targets",
			argv: []string{"unknown-tool", "--flag"},
			cwd:  cwd,
		},
		{
			name:   "env -S fail",
			argv:   []string{"env", "-S", "echo hi"},
			cwd:    cwd,
			reason: "wrapper-env-split",
		},
		{
			name:   "sudo interactive fail",
			argv:   []string{"sudo", "-i"},
			cwd:    cwd,
			reason: "wrapper-sudo-interactive",
		},
		{
			name:   "sudo chroot fail",
			argv:   []string{"sudo", "-R", "/mnt", "/bin/true"},
			cwd:    cwd,
			reason: "chroot",
		},
		{
			name:   "unknown flag fail",
			argv:   []string{"tee", "-z", "/tmp/x"},
			cwd:    cwd,
			reason: "unknown flag",
		},
		{
			name:   "unknown cp flag fail",
			argv:   []string{"cp", "-Q", "/tmp/a", "/tmp/b"},
			cwd:    cwd,
			reason: "unknown flag",
		},
		{
			name:     "patch backup bool not value",
			argv:     []string{"patch", "-b", "/tmp/out", "-o", "/tmp/dest", "-i", "/tmp/f"},
			cwd:      cwd,
			wantPath: []string{"/tmp/dest"},
		},
		{
			name:     "double dash",
			argv:     []string{"tee", "--", "-weird"},
			cwd:      cwd,
			wantPath: []string{"/home/ops/-weird"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := AnalyzeCommand(tc.argv, tc.stdin, tc.cwd)
			if tc.wantEff != nil {
				if strings.Join(got.Effective, "\x00") != strings.Join(tc.wantEff, "\x00") {
					t.Fatalf("effective = %v, want %v (reasons=%v)", got.Effective, tc.wantEff, got.Reasons)
				}
			}
			for _, path := range tc.wantPath {
				if !hasTargetPath(got, path) {
					t.Fatalf("targets %v missing %q (reasons=%v)", targetPaths(got), path, got.Reasons)
				}
			}
			for _, argv0 := range tc.wantExec {
				found := false
				for _, ex := range got.Executables {
					if ex.Argv0 == argv0 {
						found = true
					}
				}
				if !found {
					t.Fatalf("executables %+v missing %q", got.Executables, argv0)
				}
			}
			if tc.reason != "" {
				if !hasReason(got, tc.reason) {
					t.Fatalf("reasons %v missing %q", got.Reasons, tc.reason)
				}
			} else if len(tc.wantPath) > 0 && len(got.Reasons) > 0 {
				t.Fatalf("unexpected reasons %v", got.Reasons)
			}
		})
	}
}

func TestAnalyzeCommandContextAndStdin(t *testing.T) {
	got := AnalyzeCommand([]string{"sudo", "-n", "-u", "postgres", "tee", "/tmp/a"}, "#!/bin/sh\nid\n", "/home/ops")
	if len(got.Executables) != 2 {
		t.Fatalf("executables = %+v", got.Executables)
	}
	if got.Executables[0].Argv0 != "sudo" || got.Executables[0].Context.Sudo {
		t.Fatalf("sudo slot context = %+v", got.Executables[0])
	}
	cmd := got.Executables[1]
	if cmd.Argv0 != "tee" || cmd.Context.User != "postgres" || cmd.Context.PathMode != "sudo" {
		t.Fatalf("tee slot context = %+v", cmd)
	}
	if len(got.Targets) != 1 || !got.Targets[0].FromStdin || got.Targets[0].Path != "/tmp/a" {
		t.Fatalf("targets = %+v", got.Targets)
	}

	got = AnalyzeCommand([]string{"env", "-i", "tee", "/tmp/a"}, "", "/home/ops")
	if len(got.Executables) != 2 || got.Executables[1].Context.PathMode != "default" {
		t.Fatalf("env -i context = %+v", got.Executables)
	}
	if len(got.Executables[1].Context.DefaultPath) == 0 {
		t.Fatal("default path not exposed in context")
	}

	got = AnalyzeCommand([]string{"sudo", "-D", "/tmp", "tee", "x"}, "", "/home/ops")
	if len(got.Targets) != 1 || got.Targets[0].Path != "/tmp/x" {
		t.Fatalf("sudo -D targets = %+v reasons=%v", got.Targets, got.Reasons)
	}

	got = AnalyzeCommand([]string{"env", "-C", "sub", "tee", "x"}, "", "/home/ops")
	if len(got.Targets) != 1 || got.Targets[0].Path != "/home/ops/sub/x" {
		t.Fatalf("env -C targets = %+v reasons=%v", got.Targets, got.Reasons)
	}

	got = AnalyzeCommand([]string{"sudo", "-n", "-u", "postgres", "/usr/bin/true"}, "", "/home/ops")
	if got.Effective[0] != "/usr/bin/true" || got.Executables[1].ArgvIndex != 4 {
		t.Fatalf("argv indices = %+v", got.Executables)
	}
}

func TestAnalyzeCommandTargetFlags(t *testing.T) {
	got := AnalyzeCommand([]string{"install", "-m", "755", "/tmp/data", "/tmp/tool"}, "", "/home/ops")
	if len(got.Targets) == 0 || !got.Targets[0].Executable || got.Targets[0].Op != "install" {
		t.Fatalf("install targets = %+v", got.Targets)
	}
	got = AnalyzeCommand([]string{"install", "-m", "644", "/tmp/data", "/tmp/tool"}, "", "/home/ops")
	if len(got.Targets) == 0 || got.Targets[0].Executable {
		t.Fatalf("install 644 targets = %+v", got.Targets)
	}
	got = AnalyzeCommand([]string{"chmod", "+x", "/tmp/x"}, "", "/home/ops")
	if len(got.Targets) != 1 || !got.Targets[0].Executable || got.Targets[0].Op != "chmod" {
		t.Fatalf("chmod +x target = %+v", got.Targets)
	}
	got = AnalyzeCommand([]string{"chmod", "600", "/tmp/x"}, "", "/home/ops")
	if len(got.Targets) != 1 || got.Targets[0].Executable {
		t.Fatalf("chmod 600 target = %+v", got.Targets)
	}
	got = AnalyzeCommand([]string{"chmod", "-x", "/tmp/x"}, "", "/home/ops")
	if len(got.Targets) != 1 || got.Targets[0].Executable {
		t.Fatalf("chmod -x target = %+v", got.Targets)
	}
	got = AnalyzeCommand([]string{"chmod", "u+x,go-x", "/tmp/x"}, "", "/home/ops")
	if len(got.Targets) != 1 || !got.Targets[0].Executable {
		t.Fatalf("chmod u+x,go-x target = %+v", got.Targets)
	}
	got = AnalyzeCommand([]string{"dd", "of=/tmp/b"}, "data", "/home/ops")
	if len(got.Targets) != 1 || !got.Targets[0].FromStdin || got.Targets[0].Path != "/tmp/b" {
		t.Fatalf("dd target = %+v", got.Targets)
	}
	got = AnalyzeCommand([]string{"tee", "/dev/sda"}, "", "/home/ops")
	if len(got.Targets) != 1 || !got.Targets[0].Device {
		t.Fatalf("tee device target = %+v", got.Targets)
	}
	got = AnalyzeCommand([]string{"tee", "/dev/null"}, "", "/home/ops")
	if len(got.Targets) != 0 {
		t.Fatalf("tee stream must have no targets: %+v", got.Targets)
	}
	got = AnalyzeCommand([]string{"mv", "/tmp/a", "/tmp/b"}, "", "/home/ops")
	var sawSource, sawDest bool
	for _, target := range got.Targets {
		if target.Op == "move-src" && target.Path == "/tmp/a" {
			sawSource = true
		}
		if target.Op == "move" && target.Path == "/tmp/b" {
			sawDest = true
		}
	}
	if !sawSource || !sawDest {
		t.Fatalf("mv targets = %+v", got.Targets)
	}
	got = AnalyzeCommand([]string{"rm", "-rf", "/tmp/x"}, "", "/home/ops")
	if len(got.Targets) != 1 || !got.Targets[0].Remove || !got.Targets[0].Recursive {
		t.Fatalf("rm target = %+v", got.Targets)
	}
	got = AnalyzeCommand([]string{"/usr/bin/command", "-p", "/bin/true"}, "", "/home/ops")
	if len(got.Executables) != 2 || got.Executables[1].Context.PathMode != "default" {
		t.Fatalf("/usr/bin/command -p context = %+v", got.Executables)
	}
	got = AnalyzeCommand([]string{"sudo", "-E", "-n", "/bin/true"}, "", "/home/ops")
	if got.Executables[len(got.Executables)-1].Context.PathMode != "ops" {
		t.Fatalf("sudo -E context = %+v", got.Executables)
	}
}

func TestAnalyzeCommandDeterministic(t *testing.T) {
	argvs := [][]string{
		{"sudo", "tee", "/tmp/x"},
		{"cp", "-t", "/tmp", "/etc/hosts"},
		{"let", "x=1"},
		{"sed", "-i", "s/a/b/", "/tmp/x"},
	}
	for _, argv := range argvs {
		a := AnalyzeCommand(argv, "", "/home/ops")
		b := AnalyzeCommand(argv, "", "/home/ops")
		if strings.Join(a.Reasons, "|") != strings.Join(b.Reasons, "|") || len(a.Targets) != len(b.Targets) {
			t.Fatalf("non-deterministic for %v: %+v vs %+v", argv, a, b)
		}
	}
}

func TestModeEnablesExec(t *testing.T) {
	cases := []struct {
		mode string
		want bool
	}{
		{"", false},
		{"x", true},
		{"X", true},
		{"u+x", true},
		{"+x", true},
		{"=x", true},
		{"u+x,go-x", true},
		{"u+x,-x", true},
		{"-x,u+x", true},
		{" u+x , -x ", true},
		{"-x", false},
		{"-X", false},
		{"-x,-X", false},
		{"-u+x", false},
		{"-x,r", false},
		{"u-x,g+x", true},
		{"u-wx,go-wx", true},
		{"a-x", true},
		{"abcx", true},
		{"x7", true},
		{"644", false},
		{"600", false},
		{"000", false},
		{"755", true},
		{"700", true},
		{"111", true},
		{"777", true},
		{"7777", true},
		{"7555", true},
		{"1111", true},
		{"0700", true},
		{"0755", true},
		{"0644", false},
		{"0444", false},
		{"1755", true},
		{"4755", true},
		{"001", true},
		{"100", true},
		{"010", true},
		{"012", true},
		{"002", false},
		{"020", false},
		{"200", false},
		{"654", true},
		{"640", false},
		{"7", false},
		{"77", false},
		{"10", false},
		{"08", false},
		{"0788", false},
		{"o755", false},
		{"7 55", false},
		{"-755", false},
		{"755\n", false},
	}
	for _, tc := range cases {
		if got := modeEnablesExec(tc.mode); got != tc.want {
			t.Errorf("modeEnablesExec(%q) = %v, want %v", tc.mode, got, tc.want)
		}
	}
}
