// effective_test.go: тесты снятия обёрток для планировщика.
package gate

import (
	"strings"
	"testing"
)

func TestEffectiveArgvStripsWrappers(t *testing.T) {
	cases := []struct {
		name string
		argv []string
		want []string
		ok   bool
	}{
		{"plain", []string{"systemctl", "restart", "nginx"}, []string{"systemctl", "restart", "nginx"}, true},
		{"sudo", []string{"sudo", "systemctl", "restart", "nginx"}, []string{"systemctl", "restart", "nginx"}, true},
		{"sudo flags", []string{"sudo", "-n", "-u", "root", "systemctl", "restart", "nginx"}, []string{"systemctl", "restart", "nginx"}, true},
		{"nested", []string{"env", "LANG=C", "nice", "-n", "5", "timeout", "10", "systemctl", "restart", "nginx"}, []string{"systemctl", "restart", "nginx"}, true},
		{"wrapper without command", []string{"sudo", "-n"}, nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ClassifyEffectiveArgv(tc.argv)
			if ok != tc.ok || strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Fatalf("EffectiveArgv(%v) = %v, %v; want %v, %v", tc.argv, got, ok, tc.want, tc.ok)
			}
		})
	}
}
