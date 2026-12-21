// reads_test.go: тесты детерминированного сбора статических read-путей из shell и argv.
package gate

import (
	"slices"
	"strings"
	"testing"
)

func hasReadPath(analysis ReadAnalysis, want, user string, redirect bool) bool {
	for _, item := range analysis.Reads {
		if item.Path == want && item.User == user && item.Redirect == redirect {
			return true
		}
	}
	return false
}

func hasReadReason(analysis ReadAnalysis, substr string) bool {
	for _, reason := range analysis.Reasons {
		if strings.Contains(reason, substr) {
			return true
		}
	}
	return false
}

func TestAnalyzeShellReadsPathsWrappersAndRedirects(t *testing.T) {
	cwd := "/home/ops"
	cases := []struct {
		name     string
		command  string
		cwd      string
		wantPath string
		wantUser string
		redirect bool
	}{
		{"ordinary", "cat /etc/hosts", cwd, "/etc/hosts", "", false},
		{"proc self root", "cat /proc/self/root/etc/shadow", cwd, "/proc/self/root/etc/shadow", "", false},
		{"proc pid root sudo", "sudo -n cat /proc/1/root/etc/hosts", cwd, "/proc/1/root/etc/hosts", "root", false},
		{"proc self cwd", "cat /proc/self/cwd/alias", cwd, "/proc/self/cwd/alias", "", false},
		{"sudo user", "sudo -n -u app cat /tmp/alias", cwd, "/tmp/alias", "app", false},
		{"sudo chdir", "sudo -n -D /etc cat shadow", cwd, "/etc/shadow", "root", false},
		{"env chdir", "env -C /etc cat shadow", cwd, "/etc/shadow", "", false},
		{"env relative chdir", "env -C subdir cat .env", cwd, "/home/ops/subdir/.env", "", false},
		{"read redirect", "cat < /proc/self/root/etc/shadow", cwd, "/proc/self/root/etc/shadow", "", true},
		{"pipe", "cat /etc/hosts | grep nginx", cwd, "/etc/hosts", "", false},
		{"two commands", "cat /etc/hosts; cat /etc/group", cwd, "/etc/group", "", false},
		{"relative with cwd", "cat etc/shadow", cwd, "/home/ops/etc/shadow", "", false},
		{"relative traversal", "cat ../../etc/shadow", "/home/ops", "/etc/shadow", "", false},
		{"dotdot absolute", "cat /tmp/../etc/shadow", cwd, "/etc/shadow", "", false},
		{"grep dynamic pattern", "grep $PATTERN /var/log/app.log", cwd, "/var/log/app.log", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			analysis := AnalyzeShellReads(tc.command, tc.cwd)
			if len(analysis.Reasons) != 0 {
				t.Fatalf("reasons = %v, want none", analysis.Reasons)
			}
			if !hasReadPath(analysis, tc.wantPath, tc.wantUser, tc.redirect) {
				t.Fatalf("reads = %+v, want %s user=%q redirect=%v",
					analysis.Reads, tc.wantPath, tc.wantUser, tc.redirect)
			}
		})
	}
}

func TestAnalyzeShellReadsFailsClosedOnDynamicAndUnknownCwd(t *testing.T) {
	cases := []struct {
		name    string
		command string
		cwd     string
		reason  string
		needs   bool
	}{
		{"dynamic variable", "cat $FILE", "/home/ops", "read-path-dynamic", false},
		{"dynamic quoted", `cat "$SECRET_PATH"`, "/home/ops", "read-path-dynamic", false},
		{"glob", "cat /etc/shad*", "/home/ops", "read-path-dynamic", false},
		{"brace", "cat /etc/shad{w,}", "/home/ops", "read-path-dynamic", false},
		{"tilde", "cat ~/.ssh/id_rsa", "/home/ops", "read-path-dynamic", false},
		{"dynamic redirect", "cat < /etc/shad*", "/home/ops", "read-path-dynamic", false},
		{"dynamic redirect variable", "cat < \"$SECRET\"", "/home/ops", "read-path-dynamic", false},
		{"relative unknown cwd", "cat shadow", "", "read-path-unknown-cwd", true},
		{"dotdot unknown cwd", "cat ../../etc/shadow", "", "read-path-unknown-cwd", true},
		{"relative redirect unknown cwd", "cat < shadow", "", "read-path-unknown-cwd", true},
		{"relative chdir unknown cwd", "env -C subdir cat shadow", "", "relative-cwd-unknown", true},
		{"sudo chroot", "sudo -n -R /tmp cat /etc/hosts", "/home/ops", "read-path-chroot", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			analysis := AnalyzeShellReads(tc.command, tc.cwd)
			if len(analysis.Reads) != 0 {
				t.Fatalf("reads = %+v, want fail-closed", analysis.Reads)
			}
			if !hasReadReason(analysis, tc.reason) {
				t.Fatalf("reasons = %v, want %q", analysis.Reasons, tc.reason)
			}
			if analysis.NeedsCwd != tc.needs {
				t.Fatalf("NeedsCwd = %v, want %v", analysis.NeedsCwd, tc.needs)
			}
		})
	}
}

func TestAnalyzeReadsArgvAndCommandAnalysis(t *testing.T) {
	analysis := AnalyzeReads([]string{"sudo", "-n", "cat", "/proc/self/root/etc/shadow"}, "/home/ops")
	if len(analysis.Reasons) != 0 {
		t.Fatalf("reasons = %v", analysis.Reasons)
	}
	if !hasReadPath(analysis, "/proc/self/root/etc/shadow", "root", false) {
		t.Fatalf("reads = %+v", analysis.Reads)
	}

	dynamic := AnalyzeReads([]string{"cat", "/etc/shad*"}, "/home/ops")
	if len(dynamic.Reads) != 0 || !hasReadReason(dynamic, "read-path-dynamic") {
		t.Fatalf("dynamic = %+v", dynamic)
	}
	unknown := AnalyzeReads([]string{"cat", "shadow"}, "")
	if len(unknown.Reads) != 0 || !unknown.NeedsCwd || !hasReadReason(unknown, "read-path-unknown-cwd") {
		t.Fatalf("unknown cwd = %+v", unknown)
	}

	command := AnalyzeCommand([]string{"sudo", "-n", "-u", "app", "cat", "/tmp/alias"}, "", "/home/ops")
	if !slices.ContainsFunc(command.Reads, func(item ReadPath) bool {
		return item.Path == "/tmp/alias" && item.User == "app"
	}) {
		t.Fatalf("CommandAnalysis.Reads = %+v", command.Reads)
	}
}

func TestAnalyzeShellReadsSkipsURLsAndFindPatterns(t *testing.T) {
	for _, command := range []string{
		"curl -s http://127.0.0.1:8080/health",
		"curl -s --url http://127.0.0.1:8080/health",
		"find /etc/nginx -name '*.conf'",
	} {
		t.Run(command, func(t *testing.T) {
			analysis := AnalyzeShellReads(command, "/home/ops")
			if len(analysis.Reasons) != 0 {
				t.Fatalf("reasons = %v, want none", analysis.Reasons)
			}
			if strings.HasPrefix(command, "curl") && len(analysis.Reads) != 0 {
				t.Fatalf("curl reads = %+v, want none", analysis.Reads)
			}
			if strings.HasPrefix(command, "find") && !hasReadPath(analysis, "/etc/nginx", "", false) {
				t.Fatalf("find reads = %+v, want /etc/nginx", analysis.Reads)
			}
		})
	}
}

func TestStatFormatValueFlagsAreNotPaths(t *testing.T) {
	format := "%n %U:%G %a %y"
	analysis := AnalyzeShellReads("stat -c '"+format+"' /home/ops", "/home/ops")
	if len(analysis.Reasons) != 0 {
		t.Fatalf("reasons = %v, want none", analysis.Reasons)
	}
	if len(analysis.Reads) != 1 || analysis.Reads[0].Path != "/home/ops" {
		t.Fatalf("reads = %+v, want only /home/ops", analysis.Reads)
	}

	for _, command := range []string{
		"stat --format=%s /etc/nginx/nginx.conf",
		"stat --printf '%n\\n' /etc/nginx/nginx.conf",
	} {
		analysis := AnalyzeShellReads(command, "/home/ops")
		if len(analysis.Reasons) != 0 {
			t.Fatalf("%s: reasons = %v", command, analysis.Reasons)
		}
		if len(analysis.Reads) != 1 || analysis.Reads[0].Path != "/etc/nginx/nginx.conf" {
			t.Fatalf("%s: reads = %+v", command, analysis.Reads)
		}
	}

	secret := AnalyzeShellReads("stat -c /etc/shadow /etc/hosts", "/home/ops")
	if len(secret.Reads) != 1 || secret.Reads[0].Path != "/etc/hosts" {
		t.Fatalf("secret-like format reads = %+v, want only /etc/hosts", secret.Reads)
	}
}
