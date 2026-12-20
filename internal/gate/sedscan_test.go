// sedscan_test.go: тесты консервативного разбора sed-скриптов.
package gate

import (
	"slices"
	"testing"
)

func TestScanSedScriptNoopCommands(t *testing.T) {
	scripts := []string{
		"",
		" \t\n;\r",
		"p;d;P;D;g;G;h;H;x;n;N;z;F;={}",
		"p\n d\rd;p",
		"  ",
	}
	for _, script := range scripts {
		if got := scanSedScript(script); got.Writes != nil || got.Exec || got.Unknown != "" {
			t.Errorf("scanSedScript(%q) = %+v, want zero", script, got)
		}
	}
}

func TestScanSedScriptAddresses(t *testing.T) {
	scripts := []string{
		"1p",
		"$p",
		"1,5p",
		"1!p",
		"1,5!p",
		"1~2p",
		"1,+5p",
		"$!d",
		"0,/re/p",
		"1, 5p",
		"!/re/p",
		"/re/p",
		"/re/!p",
		"/re/Ip",
		"/re/Mp",
		`\#re#p`,
		`\%a\%b%p`,
		`/a\/b/p`,
		`/[a/b]/p`,
		"/a\\\nb/p",
		"!",
		"1",
		"/re/",
		`\#re#`,
		"1,5{/err/p}",
		",p",
		",,/re/p",
	}
	for _, script := range scripts {
		if got := scanSedScript(script); got.Writes != nil || got.Exec || got.Unknown != "" {
			t.Errorf("scanSedScript(%q) = %+v, want zero", script, got)
		}
	}
}

func TestScanSedScriptAddressErrors(t *testing.T) {
	cases := []struct {
		script  string
		unknown string
	}{
		{`\`, "dangling backslash address"},
		{`\#abc`, "unterminated address regex"},
		{"/abc", "unterminated address regex"},
		{"/", "unterminated address regex"},
		{"/a[/", "unterminated address regex"},
		{"/[a/]p", "unterminated address regex"},
		{"/a\nb/", "unterminated address regex"},
		{"/re/IMp", "unknown sed command M"},
	}
	for _, tc := range cases {
		got := scanSedScript(tc.script)
		if got.Unknown != tc.unknown {
			t.Errorf("scanSedScript(%q).Unknown = %q, want %q", tc.script, got.Unknown, tc.unknown)
		}
	}
}

func TestScanSedScriptSubstitute(t *testing.T) {
	cases := []struct {
		script string
		want   sedScan
	}{
		{"s/a/b/", sedScan{}},
		{"s|a|b|", sedScan{}},
		{"s,a,b,g", sedScan{}},
		{"s;a;b;", sedScan{}},
		{`s/a\/b/c/`, sedScan{}},
		{"s/[a/b]/c/g", sedScan{}},
		{"s/a/b/gp2I3mM", sedScan{}},
		{"s/a/b/i", sedScan{}},
		{"s/a/b/e", sedScan{Exec: true}},
		{"s/a/b/ge", sedScan{Exec: true}},
		{"s/a/b/e; p", sedScan{Exec: true}},
		{"s/a/b/w /tmp/out", sedScan{Writes: []string{"/tmp/out"}}},
		{"s/a/b/gw /tmp/out; p", sedScan{Writes: []string{"/tmp/out"}}},
		{"s/a/b/w  /tmp/a b ", sedScan{Writes: []string{"/tmp/a b"}}},
		{"s/a/b/w /tmp/out}", sedScan{Writes: []string{"/tmp/out}"}}},
		{"s/a/b/}", sedScan{}},
		{"s/a/b/g}", sedScan{}},
		{"s/a/b/w /tmp/a; s/c/d/w /tmp/b\nW /tmp/c", sedScan{Writes: []string{"/tmp/a", "/tmp/b", "/tmp/c"}}},
	}
	for _, tc := range cases {
		got := scanSedScript(tc.script)
		if got.Unknown != tc.want.Unknown || got.Exec != tc.want.Exec || !slices.Equal(got.Writes, tc.want.Writes) {
			t.Errorf("scanSedScript(%q) = %+v, want %+v", tc.script, got, tc.want)
		}
	}
}

func TestScanSedScriptSubstituteErrors(t *testing.T) {
	cases := []struct {
		script  string
		unknown string
	}{
		{"s", "s without delimiter"},
		{"s\n", "s bad delimiter"},
		{`s\`, "s bad delimiter"},
		{"s/a", "s unterminated pattern"},
		{"s/a\ne/", "s unterminated pattern"},
		{"s/a/b", "s unterminated replacement"},
		{"s/a/b\ne", "s unterminated replacement"},
		{"s/a/b/w", "s///w without filename"},
		{"s/a/b/w   ", "s///w without filename"},
		{"s/a/b/w ;p", "s///w without filename"},
		{"s/a/b/z", "unknown s flag z"},
		{"s/a/b/x", "unknown s flag x"},
		{"s/a/b/G", "unknown s flag G"},
	}
	for _, tc := range cases {
		got := scanSedScript(tc.script)
		if got.Unknown != tc.unknown {
			t.Errorf("scanSedScript(%q).Unknown = %q, want %q", tc.script, got.Unknown, tc.unknown)
		}
	}
}

func TestScanSedScriptTranslate(t *testing.T) {
	okScripts := []string{
		"y/a/b/",
		"y|abc|xyz|",
		"y#a#b#",
		`y/a\/b/c/`,
		"y/[a/b]/c/",
		"y/a/b/p",
	}
	for _, script := range okScripts {
		if got := scanSedScript(script); got.Unknown != "" || got.Exec || got.Writes != nil {
			t.Errorf("scanSedScript(%q) = %+v, want zero", script, got)
		}
	}
	for _, tc := range []struct {
		script  string
		unknown string
	}{
		{"y", "y without delimiter"},
		{"y/a", "y unterminated"},
		{"y/a/b", "y unterminated"},
		{"y\n", "y unterminated"},
	} {
		got := scanSedScript(tc.script)
		if got.Unknown != tc.unknown {
			t.Errorf("scanSedScript(%q).Unknown = %q, want %q", tc.script, got.Unknown, tc.unknown)
		}
	}
}

func TestScanSedScriptWritesAndExec(t *testing.T) {
	cases := []struct {
		script string
		want   sedScan
	}{
		{"w /tmp/x", sedScan{Writes: []string{"/tmp/x"}}},
		{"W /tmp/y", sedScan{Writes: []string{"/tmp/y"}}},
		{"w  /tmp/x  ", sedScan{Writes: []string{"/tmp/x"}}},
		{"W/path", sedScan{Writes: []string{"/path"}}},
		{"w /tmp/x; p", sedScan{Writes: []string{"/tmp/x"}}},
		{"1w /tmp/x", sedScan{Writes: []string{"/tmp/x"}}},
		{"$W /tmp/y", sedScan{Writes: []string{"/tmp/y"}}},
		{"w /tmp/x\nW /tmp/y", sedScan{Writes: []string{"/tmp/x", "/tmp/y"}}},
		{"p\rw /tmp/x\r", sedScan{Writes: []string{"/tmp/x"}}},
		{"1,5{/err/s/a/b/g; w /tmp/x\n}", sedScan{Writes: []string{"/tmp/x"}}},
		{"/re/!{p;d}; $s/a/b/w /tmp/x", sedScan{Writes: []string{"/tmp/x"}}},
		{"e id", sedScan{Exec: true}},
		{"e", sedScan{Exec: true}},
		{"1e id; p", sedScan{Exec: true}},
		{"e touch /tmp/x\np", sedScan{Exec: true}},
		{"e id\nk", sedScan{Exec: true, Unknown: "unknown sed command k"}},
		{"r /tmp/x", sedScan{}},
		{"R /tmp/x", sedScan{}},
		{"r", sedScan{}},
		{"r /tmp/x; p", sedScan{}},
		{"a hello", sedScan{}},
		{"i hello", sedScan{}},
		{"c hello", sedScan{}},
		{"a", sedScan{}},
		{"a hello\\\nworld\np", sedScan{}},
		{"a hello\nw /tmp/x", sedScan{Writes: []string{"/tmp/x"}}},
		{"a hello\\", sedScan{}},
		{"i\np", sedScan{}},
		{"c foo; w /tmp/x", sedScan{}},
		{"a\\\nw /tmp/x", sedScan{}},
		{"a foo\\k\nw /tmp/x", sedScan{Writes: []string{"/tmp/x"}}},
		{"b label; p", sedScan{}},
		{"b label\np", sedScan{}},
		{"b", sedScan{}},
		{"t; T; :; l; q; Q; L", sedScan{}},
		{"q 5", sedScan{}},
		{"l 20", sedScan{}},
		{": start", sedScan{}},
	}
	for _, tc := range cases {
		got := scanSedScript(tc.script)
		if got.Unknown != tc.want.Unknown || got.Exec != tc.want.Exec || !slices.Equal(got.Writes, tc.want.Writes) {
			t.Errorf("scanSedScript(%q) = %+v, want %+v", tc.script, got, tc.want)
		}
	}
}

func TestScanSedScriptUnknownCommands(t *testing.T) {
	cases := []struct {
		script  string
		unknown string
	}{
		{"w", "w without filename"},
		{"w   ", "w without filename"},
		{"w ;p", "w without filename"},
		{"1w", "w without filename"},
		{"v", "unknown sed command v"},
		{"1v", "unknown sed command v"},
		{"#comment", "unknown sed command #"},
		{"?", "unknown sed command ?"},
		{"p k", "unknown sed command k"},
		{"1k", "unknown sed command k"},
		{"s/a/b/;k", "unknown sed command k"},
		{"a text\nk", "unknown sed command k"},
		{"b label; k", "unknown sed command k"},
		{"q5;k", "unknown sed command k"},
	}
	for _, tc := range cases {
		got := scanSedScript(tc.script)
		if got.Unknown != tc.unknown {
			t.Errorf("scanSedScript(%q).Unknown = %q, want %q", tc.script, got.Unknown, tc.unknown)
		}
	}
}
