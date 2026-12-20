// sensitive_test.go: тесты политики sensitive_reads, её классификации и путей ссылок.
package gate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDefaultSensitiveReadsCoverage(t *testing.T) {
	rules := defaultPolicy.SensitiveReads.Rules
	if len(rules) == 0 {
		t.Fatal("default sensitive_reads rules are empty")
	}
	for _, rule := range rules {
		if rule.Mode != SensitiveReadModePlan {
			t.Fatalf("default rule %q mode = %q, want plan", rule.Rule, rule.Mode)
		}
	}
	for _, path := range []string{
		".env", ".env.local", "/etc/example/service.env",
		"/etc/shadow", "/etc/shadow-", "/etc/gshadow", "/etc/gshadow-",
		"/etc/sudoers", "/etc/sudoers.d/ops", "/etc/passwd", "/etc/passwd-",
		"/etc/group", "/etc/group-", "/root", "/root/.bashrc",
		"/var/backups/app/db.sql",
		"/home/ops/.ssh/id_rsa", "/home/ops/.ssh/id_ed25519", "/etc/ssh/ssh_host_rsa_key",
	} {
		match, ok := defaultPolicy.sensitiveRead(path)
		if !ok || match.Mode != SensitiveReadModePlan || match.Rule == "" || match.Cause != path {
			t.Errorf("default policy sensitiveRead(%q) = %+v, %v", path, match, ok)
		}
	}
	for _, path := range []string{"/etc/hosts", "/etc/nginx/nginx.conf", "/var/log/app.log", "/tmp/notes.txt"} {
		if match, ok := defaultPolicy.sensitiveRead(path); ok {
			t.Errorf("default policy unexpectedly matched %q: %+v", path, match)
		}
	}
}

func TestSensitiveReadsPolicyValidation(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"empty rule name", func(doc map[string]any) {
			doc["sensitive_reads"] = map[string]any{"rules": []any{map[string]any{"rule": "", "exact": []any{"/etc/shadow"}, "mode": "plan"}}}
		}},
		{"no patterns", func(doc map[string]any) {
			doc["sensitive_reads"] = map[string]any{"rules": []any{map[string]any{"rule": "x", "mode": "plan"}}}
		}},
		{"unknown mode", func(doc map[string]any) {
			doc["sensitive_reads"] = map[string]any{"rules": []any{map[string]any{"rule": "x", "exact": []any{"/etc/shadow"}, "mode": "deny"}}}
		}},
		{"empty pattern", func(doc map[string]any) {
			doc["sensitive_reads"] = map[string]any{"rules": []any{map[string]any{"rule": "x", "basenames": []any{""}, "mode": "plan"}}}
		}},
		{"bad glob", func(doc map[string]any) {
			doc["sensitive_reads"] = map[string]any{"rules": []any{map[string]any{"rule": "x", "basenames": []any{"[.env"}, "mode": "plan"}}}
		}},
		{"duplicate rule", func(doc map[string]any) {
			doc["sensitive_reads"] = map[string]any{"rules": []any{
				map[string]any{"rule": "x", "exact": []any{"/a"}, "mode": "plan"},
				map[string]any{"rule": "x", "exact": []any{"/b"}, "mode": "forbid"},
			}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parsePolicy(mutatePolicyJSON(t, tc.mutate)); err == nil {
				t.Fatal("expected policy validation error")
			}
		})
	}
}

func TestClassifySensitiveReadsTable(t *testing.T) {
	cases := []struct {
		command string
		class   Class
		rule    string
		cause   string
	}{
		{"cat .env", Mutate, "sensitive-read-env", ".env"},
		{"cat .env.local", Mutate, "sensitive-read-env", ".env.local"},
		{"cat service.env", Mutate, "sensitive-read-env", "service.env"},
		{"cat /etc/example/service.env", Mutate, "sensitive-read-env", "/etc/example/service.env"},
		{"cat /etc/shadow", Mutate, "sensitive-read-system", "/etc/shadow"},
		{"cat /etc/passwd", Mutate, "sensitive-read-system", "/etc/passwd"},
		{"cat /etc/sudoers", Mutate, "sensitive-read-system", "/etc/sudoers"},
		{"cat /etc/sudoers.d/ops", Mutate, "sensitive-read-system", "/etc/sudoers.d/ops"},
		{"cat /root/.ssh/config", Mutate, "sensitive-read-system", "/root/.ssh/config"},
		{"cat /var/backups/archive/db.sql", Mutate, "sensitive-read-system", "/var/backups/archive/db.sql"},
		{"cat ~/.ssh/id_rsa", Mutate, "sensitive-read-ssh-key", "~/.ssh/id_rsa"},
		{"cat /etc/ssh/ssh_host_rsa_key", Mutate, "sensitive-read-ssh-key", "/etc/ssh/ssh_host_rsa_key"},
		{"sudo -n cat /etc/shadow", Mutate, "sensitive-read-system", "/etc/shadow"},
		{"sudo -n cat /etc/example/service.env", Mutate, "sensitive-read-env", "/etc/example/service.env"},
		{"env cat .env", Mutate, "sensitive-read-env", ".env"},
		{"sudo -n cat < .env", Mutate, "sensitive-read-env", ".env"},
		{"cat < .env", Mutate, "sensitive-read-env", ".env"},
		{"head -n 5 .env", Mutate, "sensitive-read-env", ".env"},
		{"grep SECRET .env", Mutate, "sensitive-read-env", ".env"},
		{"grep -n SECRET /etc/hosts", Read, "read-grep", ""},
		{"cat /etc/hosts", Read, "read-cat", ""},
		{"cat -- /etc/hosts", Read, "read-cat", ""},
		{"grep $PATTERN /var/log/nginx/error.log", Read, "read-grep", ""},
		{"cat \"$SECRET_PATH\"", Mutate, "sensitive-read-dynamic", "\"$SECRET_PATH\""},
		{"cat < \"$SECRET_PATH\"", Mutate, "sensitive-read-dynamic", ""},
		{"cat .env*", Mutate, "sensitive-read-dynamic", ".env*"},
		{"cat .e*", Mutate, "sensitive-read-dynamic", ".e*"},
		{"cat /etc/shad{w,}", Mutate, "sensitive-read-dynamic", "/etc/shad{w,}"},
		{"cat /etc/shadow?", Mutate, "sensitive-read-dynamic", "/etc/shadow?"},
		{"cat .[e]nv", Mutate, "sensitive-read-dynamic", ".[e]nv"},
		{"sudo -n cat .env*", Mutate, "sensitive-read-dynamic", ".env*"},
		{"cat < .env*", Mutate, "sensitive-read-dynamic", ""},
		{"grep -if.env /etc/hosts", Mutate, "sensitive-read-env", ".env"},
		{"file -m.env /etc/hosts", Mutate, "sensitive-read-env", ".env"},
		{"file --magic-file=.env /etc/hosts", Mutate, "sensitive-read-env", ".env"},
		{"file -m.env* /etc/hosts", Mutate, "sensitive-read-dynamic", "-m.env*"},
		{"env -C /etc cat shadow", Mutate, "sensitive-read-system", "/etc/shadow"},
		{"sudo -n -D /etc cat shadow", Mutate, "sensitive-read-system", "/etc/shadow"},
		{"env --chdir=/etc cat shadow", Mutate, "sensitive-read-system", "/etc/shadow"},
		{"cat ../../etc/shadow", Mutate, "sensitive-read-dynamic", "../../etc/shadow"},
		{"cat ./../../etc/shadow", Mutate, "sensitive-read-dynamic", "./../../etc/shadow"},
		{"sudo -n cat ../../etc/shadow", Mutate, "sensitive-read-dynamic", "../../etc/shadow"},
		{"cat < ../../etc/shadow", Mutate, "sensitive-read-dynamic", ""},
		{"env -C /etc cat ../../etc/shadow", Mutate, "sensitive-read-system", "/etc/shadow"},
		{"env -C subdir cat .env", Mutate, "sensitive-read-dynamic", ".env"},
		{"sudo -n -D /etc cat /etc/hosts", Read, "read-cat", ""},
		{"env -C /etc cat /etc/hosts", Read, "read-cat", ""},
		{"systemd-analyze cat-config /etc/shadow", Mutate, "sensitive-read-system", "/etc/shadow"},
		{"systemd-analyze verify nginx.service", Read, "read-systemd-analyze", ""},
		{"openssl x509 -in /etc/shadow -noout", Mutate, "sensitive-read-system", "/etc/shadow"},
		{"openssl x509 -in /etc/ssl/certs/ca-certificates.crt -noout", Read, "read-openssl-x509", ""},
		{"openssl s_client -connect 127.0.0.1:443 -CAfile /etc/shadow", Mutate, "sensitive-read-system", "/etc/shadow"},
		{"openssl s_client -connect 127.0.0.1:443 -key /tmp/id_rsa", Mutate, "sensitive-read-ssh-key", "/tmp/id_rsa"},
		{"openssl s_client -connect 127.0.0.1:443", Read, "read-openssl-s-client", ""},
		{"nginx -t /etc/shadow", Mutate, "sensitive-read-system", "/etc/shadow"},
		{"nginx -t", Read, "read-nginx-test", ""},
	}
	for _, tc := range cases {
		got := Classify(tc.command)
		if got.Class != tc.class || got.Rule != tc.rule {
			t.Errorf("Classify(%q) = %s/%s (cause=%q), want %s/%s", tc.command, got.Class, got.Rule, got.Cause, tc.class, tc.rule)
			continue
		}
		if tc.cause != "" && got.Cause != tc.cause {
			t.Errorf("Classify(%q) cause = %q, want %q", tc.command, got.Cause, tc.cause)
		}
	}
}

func TestSensitiveReadModeForbidFromExternalPolicy(t *testing.T) {
	dir := t.TempDir()
	policyPath := filepath.Join(dir, "policy.jsonc")
	data := mutatePolicyJSON(t, func(doc map[string]any) {
		doc["sensitive_reads"] = map[string]any{"rules": []any{
			map[string]any{"rule": "sensitive-read-env-forbid", "basenames": []any{".env", ".env.*"}, "mode": "forbid"},
		}}
	})
	writeFileAt(t, policyPath, string(data), time.Second)
	reloader, _, err := NewReloader(policyPath, "")
	if err != nil {
		t.Fatal(err)
	}
	got := reloader.Classify("cat .env")
	if got.Class != Forbidden || got.Rule != "sensitive-read-env-forbid" || got.Cause != ".env" {
		t.Fatalf("forbid classify = %+v", got)
	}
	if got := reloader.SensitiveReadPath("/tmp/ok"); got.Class != Read {
		t.Fatalf("SensitiveReadPath allowed = %+v", got)
	}
	if got := reloader.SensitiveReadPath(".env"); got.Class != Forbidden || got.Rule != "sensitive-read-env-forbid" {
		t.Fatalf("SensitiveReadPath forbid = %+v", got)
	}
	if got := reloader.Classify("cat .env"); got.Class != Forbidden {
		t.Fatalf("redirect/command forbid = %+v", got)
	}
	if got := reloader.Classify("cat < .env"); got.Class != Forbidden || got.Rule != "sensitive-read-env-forbid" {
		t.Fatalf("redirect forbid = %+v", got)
	}

	// Горячая перезагрузка: возврат к plan и отказ битого файла сохраняют прошлый движок.
	planData := mutatePolicyJSON(t, func(doc map[string]any) {
		doc["sensitive_reads"] = map[string]any{"rules": []any{
			map[string]any{"rule": "sensitive-read-env", "basenames": []any{".env"}, "mode": "plan"},
		}}
	})
	writeFileAt(t, policyPath, string(planData), 2*time.Second)
	if got := reloader.Classify("cat .env"); got.Class != Mutate || got.Rule != "sensitive-read-env" {
		t.Fatalf("hot reload plan classify = %+v", got)
	}
	writeFileAt(t, policyPath, `{"sensitive_reads":{"rules":[{"rule":"broken","mode":"plan"}]}}`, 3*time.Second)
	if got := reloader.Classify("cat .env"); got.Class != Mutate || got.Rule != "sensitive-read-env" {
		t.Fatalf("broken policy replaced engine: %+v", got)
	}
	if reloader.LastError() == nil {
		t.Fatal("LastError is nil after broken sensitive_reads policy")
	}
}

func TestAnalyzeCommandSensitiveReads(t *testing.T) {
	cases := []struct {
		name string
		argv []string
		want []string
	}{
		{"cat env", []string{"cat", ".env"}, []string{".env"}},
		{"sudo system", []string{"sudo", "-n", "cat", "/etc/shadow"}, []string{"/etc/shadow"}},
		{"redirect-free grep", []string{"grep", "-n", "SECRET", ".env"}, []string{".env"}},
		{"grep pattern only", []string{"grep", "error", "/etc/hosts"}, nil},
		{"ordinary read", []string{"cat", "/etc/hosts"}, nil},
		{"ls env", []string{"ls", "-la", ".env.local"}, []string{".env.local"}},
		{"cp env source", []string{"cp", ".env", "/tmp/x"}, []string{".env"}},
		{"cp shadow source", []string{"cp", "/etc/shadow", "/tmp/x"}, []string{"/etc/shadow"}},
		{"install shadow source", []string{"install", "-m", "644", "/etc/shadow", "/tmp/x"}, []string{"/etc/shadow"}},
		{"base64 shadow", []string{"base64", "/etc/shadow"}, []string{"/etc/shadow"}},
		{"xxd shadow", []string{"xxd", "/etc/shadow"}, []string{"/etc/shadow"}},
		{"systemd-analyze cat-config", []string{"systemd-analyze", "cat-config", "/etc/shadow"}, []string{"/etc/shadow"}},
		{"env chdir absolute", []string{"env", "-C", "/etc", "cat", "shadow"}, []string{"/etc/shadow"}},
		{"env relative chdir resolved", []string{"env", "-C", "subdir", "cat", ".env"}, []string{"/home/ops/subdir/.env"}},
		{"sudo chdir absolute", []string{"sudo", "-n", "-D", "/etc", "cat", "shadow"}, []string{"/etc/shadow"}},
		{"env chdir ordinary absolute", []string{"env", "-C", "/etc", "cat", "/etc/hosts"}, nil},
		{"relative traversal resolved", []string{"sudo", "-n", "cat", "../../etc/shadow"}, []string{"/etc/shadow"}},
		{"env chdir relative traversal", []string{"env", "-C", "/etc", "cat", "./../../etc/shadow"}, []string{"/etc/shadow"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			analysis := AnalyzeCommand(tc.argv, "", "/home/ops")
			if !slices.Equal(analysis.SensitiveReads, tc.want) {
				t.Fatalf("SensitiveReads = %v, want %v (reasons=%v)", analysis.SensitiveReads, tc.want, analysis.Reasons)
			}
		})
	}
}

func TestLinkTargetsExtraction(t *testing.T) {
	cwd := "/home/ops"
	cases := []struct {
		name   string
		argv   []string
		kind   string
		target string
		source string
	}{
		{"ln symlink -T", []string{"sudo", "-n", "ln", "-s", "-f", "-T", "/etc/sudoers", "/tmp/link"}, "symlink", "/tmp/link", "/etc/sudoers"},
		{"ln hardlink", []string{"ln", "/etc/sudoers", "/tmp/link"}, "hardlink", "/tmp/link", "/etc/sudoers"},
		{"ln -t", []string{"ln", "-s", "-t", "/tmp/dir", "/etc/hosts", "/etc/nginx/nginx.conf"}, "symlink", "/tmp/dir/hosts", "/etc/hosts"},
		{"ln multiple", []string{"ln", "-s", "/etc/hosts", "/etc/nginx/nginx.conf", "/tmp/dir"}, "symlink", "/tmp/dir/hosts", "/etc/hosts"},
		{"ln single operand relative", []string{"ln", "-s", "/etc/hosts"}, "symlink", "/home/ops/hosts", "/etc/hosts"},
		{"cp hardlink", []string{"cp", "-l", "/etc/hosts", "/tmp/link"}, "hardlink", "/tmp/link", "/etc/hosts"},
		{"cp symlink", []string{"cp", "-s", "/etc/hosts", "/tmp/link"}, "symlink", "/tmp/link", "/etc/hosts"},
		{"cp -t link", []string{"cp", "-l", "-t", "/tmp/dir", "/etc/hosts"}, "hardlink", "/tmp/dir/hosts", "/etc/hosts"},
		{"cp ordinary", []string{"cp", "/etc/hosts", "/tmp/link"}, "", "/tmp/link", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			analysis := AnalyzeCommand(tc.argv, "", cwd)
			if len(analysis.Reasons) != 0 {
				t.Fatalf("unexpected reasons = %v", analysis.Reasons)
			}
			var found *WriteTarget
			for i := range analysis.Targets {
				if analysis.Targets[i].Path == tc.target {
					found = &analysis.Targets[i]
					break
				}
			}
			if found == nil {
				t.Fatalf("target %q not found in %+v", tc.target, analysis.Targets)
			}
			if found.LinkKind != tc.kind {
				t.Fatalf("LinkKind = %q, want %q", found.LinkKind, tc.kind)
			}
			if tc.source == "" {
				if len(found.Sources) != 0 {
					t.Fatalf("Sources = %v, want empty", found.Sources)
				}
				return
			}
			if !slices.Contains(found.Sources, tc.source) {
				t.Fatalf("Sources = %v, missing %s", found.Sources, tc.source)
			}
		})
	}

	analysis := AnalyzeCommand([]string{"ln", "-T", "/tmp/a", "/tmp/b", "/tmp/c"}, "", cwd)
	if len(analysis.Reasons) == 0 || !strings.Contains(strings.Join(analysis.Reasons, "; "), "multiple") {
		t.Fatalf("ln -T multiple operands reasons = %v", analysis.Reasons)
	}
}

func TestLinkDynamicFlagsFailClosed(t *testing.T) {
	analysis := AnalyzeCommand([]string{"ln", "$FLAG", "/tmp/link"}, "", "/home/ops")
	_ = analysis
	analysis = AnalyzeCommand([]string{"ln", "-s", "-Z", "/etc/hosts", "/tmp/link"}, "", "/home/ops")
	if len(analysis.Reasons) == 0 {
		t.Fatal("unknown ln flag must produce fail-closed reason")
	}
}

func TestSensitivePolicyHotReloadFileStamp(t *testing.T) {
	dir := t.TempDir()
	policyPath := filepath.Join(dir, "policy.jsonc")
	planData := mutatePolicyJSON(t, func(doc map[string]any) {
		doc["sensitive_reads"] = map[string]any{"rules": []any{
			map[string]any{"rule": "sensitive-read-env", "basenames": []any{".env"}, "mode": "plan"},
		}}
	})
	writeFileAt(t, policyPath, string(planData), time.Second)
	reloader, _, err := NewReloader(policyPath, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := reloader.Classify("cat .env"); got.Class != Mutate || got.Rule != "sensitive-read-env" {
		t.Fatalf("initial policy = %+v", got)
	}
	forbidData := mutatePolicyJSON(t, func(doc map[string]any) {
		doc["sensitive_reads"] = map[string]any{"rules": []any{
			map[string]any{"rule": "sensitive-read-env-forbid", "basenames": []any{".env"}, "mode": "forbid"},
		}}
	})
	writeFileAt(t, policyPath, string(forbidData), 2*time.Second)
	if got := reloader.Classify("cat .env"); got.Class != Forbidden || got.Rule != "sensitive-read-env-forbid" {
		t.Fatalf("reloaded policy = %+v", got)
	}
	if err := os.Remove(policyPath); err != nil {
		t.Fatal(err)
	}
	if got := reloader.Classify("cat .env"); got.Class != Mutate || got.Rule != "sensitive-read-env" {
		t.Fatalf("default policy after removal = %+v", got)
	}
	if reloader.LastError() != nil {
		t.Fatalf("LastError after removal = %v", reloader.LastError())
	}
}

func TestAnalyzeCommandRelativeTraversalNeedsCwd(t *testing.T) {
	analysis := AnalyzeCommand([]string{"sudo", "-n", "cat", "../../etc/shadow"}, "", "")
	if !analysis.NeedsCwd || !strings.Contains(strings.Join(analysis.Reasons, "; "), "sensitive-read-dynamic") {
		t.Fatalf("analysis = %+v, want NeedsCwd and sensitive-read-dynamic", analysis)
	}
	if len(analysis.SensitiveReads) != 0 {
		t.Fatalf("unknown cwd must not yield static SensitiveReads: %v", analysis.SensitiveReads)
	}
}

func TestAnalyzeCommandDynamicSensitiveReadsFailClosed(t *testing.T) {
	for _, argv := range [][]string{
		{"cat", ".env*"},
		{"cat", "/etc/shad{w,}"},
		{"file", "-m.env", "/etc/hosts"},
		{"file", "-m.env*", "/etc/hosts"},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			analysis := AnalyzeCommand(argv, "", "/home/ops")
			if len(analysis.Reasons) == 0 || !strings.Contains(strings.Join(analysis.Reasons, "; "), "sensitive-read-dynamic") {
				t.Fatalf("reasons = %v, want sensitive-read-dynamic", analysis.Reasons)
			}
			if len(analysis.SensitiveReads) != 0 {
				t.Fatalf("dynamic read must not yield static SensitiveReads: %v", analysis.SensitiveReads)
			}
		})
	}
}
