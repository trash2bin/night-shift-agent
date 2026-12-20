// flagparse_test.go: тесты GNU-подобного разбора флагов пишущих команд.
package gate

import (
	"reflect"
	"testing"
)

func TestParseCommandArgsLongFlags(t *testing.T) {
	spec := FlagSet{
		ValueFlags:         []string{"--output", "--mode"},
		OptionalValueFlags: []string{"--backup", "--preserve"},
		BoolFlags:          []string{"--verbose", "--version", "--recursive"},
	}
	cases := []struct {
		name    string
		args    []string
		want    parsedArgs
		wantErr string
	}{
		{
			name: "value separate",
			args: []string{"--output", "/tmp/out"},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "--output", Value: "/tmp/out", Kind: "value"}}},
		},
		{
			name: "value equals",
			args: []string{"--mode=755"},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "--mode", Value: "755", Kind: "value"}}},
		},
		{
			name: "value empty equals",
			args: []string{"--mode="},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "--mode", Value: "", Kind: "value"}}},
		},
		{
			name: "value consumes flag-like next",
			args: []string{"--output", "--verbose"},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "--output", Value: "--verbose", Kind: "value"}}},
		},
		{
			name: "value consumes double dash",
			args: []string{"--output", "--", "/tmp/x"},
			want: parsedArgs{
				Pos:   []string{"/tmp/x"},
				Flags: []parsedFlag{{Flag: "--output", Value: "--", Kind: "value"}},
			},
		},
		{
			name:    "value missing",
			args:    []string{"--verbose", "--output"},
			want:    parsedArgs{Flags: []parsedFlag{{Flag: "--verbose", Kind: "bool"}}},
			wantErr: "flag --output requires a value",
		},
		{
			name: "optional bare",
			args: []string{"--backup"},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "--backup", Value: "", Kind: "optional"}}},
		},
		{
			name: "optional equals",
			args: []string{"--backup=numbered"},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "--backup", Value: "numbered", Kind: "optional"}}},
		},
		{
			name: "optional keeps next positional",
			args: []string{"--preserve", "/tmp/x"},
			want: parsedArgs{
				Pos:   []string{"/tmp/x"},
				Flags: []parsedFlag{{Flag: "--preserve", Value: "", Kind: "optional"}},
			},
		},
		{
			name: "bool",
			args: []string{"--verbose"},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "--verbose", Kind: "bool"}}},
		},
		{
			name:    "bool rejects value",
			args:    []string{"--verbose=yes"},
			want:    parsedArgs{},
			wantErr: "flag --verbose does not take a value",
		},
		{
			name:    "bool rejects empty value",
			args:    []string{"--verbose="},
			want:    parsedArgs{},
			wantErr: "flag --verbose does not take a value",
		},
		{
			name: "prefix unique bool",
			args: []string{"--verb"},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "--verbose", Kind: "bool"}}},
		},
		{
			name: "prefix unique bool keeps next positional",
			args: []string{"--rec", "/tmp"},
			want: parsedArgs{
				Pos:   []string{"/tmp"},
				Flags: []parsedFlag{{Flag: "--recursive", Kind: "bool"}},
			},
		},
		{
			name:    "prefix bool with value uses canonical name",
			args:    []string{"--verb=1"},
			want:    parsedArgs{},
			wantErr: "flag --verbose does not take a value",
		},
		{
			name:    "prefix ambiguous",
			args:    []string{"--ver"},
			want:    parsedArgs{},
			wantErr: "unknown flag --ver",
		},
		{
			name:    "unknown flag",
			args:    []string{"--nope"},
			want:    parsedArgs{},
			wantErr: "unknown flag --nope",
		},
		{
			name:    "unknown flag keeps partial result",
			args:    []string{"--output=/tmp/x", "--nope"},
			want:    parsedArgs{Flags: []parsedFlag{{Flag: "--output", Value: "/tmp/x", Kind: "value"}}},
			wantErr: "unknown flag --nope",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, errKind := parseCommandArgs(tc.args, spec, false)
			if errKind != tc.wantErr {
				t.Fatalf("parseCommandArgs(%v) error = %q, want %q", tc.args, errKind, tc.wantErr)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("parseCommandArgs(%v) = %+v, want %+v", tc.args, got, tc.want)
			}
		})
	}
}

func TestParseCommandArgsShortClusters(t *testing.T) {
	spec := FlagSet{
		ValueFlags:         []string{"-o", "-m"},
		OptionalValueFlags: []string{"-b"},
		BoolFlags:          []string{"-v", "-r", "-x"},
	}
	cases := []struct {
		name    string
		args    []string
		want    parsedArgs
		wantErr string
	}{
		{
			name: "single bool",
			args: []string{"-v"},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "-v", Kind: "bool"}}},
		},
		{
			name: "bool cluster",
			args: []string{"-vr"},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "-v", Kind: "bool"}, {Flag: "-r", Kind: "bool"}}},
		},
		{
			name: "value embedded",
			args: []string{"-o/tmp/x"},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "-o", Value: "/tmp/x", Kind: "value"}}},
		},
		{
			name: "value separate",
			args: []string{"-m", "755"},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "-m", Value: "755", Kind: "value"}}},
		},
		{
			name: "bool then value consumes next",
			args: []string{"-vo", "/tmp/x"},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "-v", Kind: "bool"}, {Flag: "-o", Value: "/tmp/x", Kind: "value"}}},
		},
		{
			name: "value consumes flag-like next",
			args: []string{"-o", "-v"},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "-o", Value: "-v", Kind: "value"}}},
		},
		{
			name:    "value missing",
			args:    []string{"-vr", "-o"},
			want:    parsedArgs{Flags: []parsedFlag{{Flag: "-v", Kind: "bool"}, {Flag: "-r", Kind: "bool"}}},
			wantErr: "flag -o requires a value",
		},
		{
			name: "optional eats rest of cluster",
			args: []string{"-bo"},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "-b", Value: "o", Kind: "optional"}}},
		},
		{
			name: "optional eats next cluster char",
			args: []string{"-bv"},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "-b", Value: "v", Kind: "optional"}}},
		},
		{
			name: "bool then optional empty",
			args: []string{"-vb"},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "-v", Kind: "bool"}, {Flag: "-b", Value: "", Kind: "optional"}}},
		},
		{
			name: "value embedded consumes rest",
			args: []string{"-ov"},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "-o", Value: "v", Kind: "value"}}},
		},
		{
			name:    "unknown in cluster",
			args:    []string{"-vz"},
			want:    parsedArgs{Flags: []parsedFlag{{Flag: "-v", Kind: "bool"}}},
			wantErr: "unknown flag -z in -vz",
		},
		{
			name:    "unknown first in cluster",
			args:    []string{"-zv"},
			want:    parsedArgs{},
			wantErr: "unknown flag -z in -zv",
		},
		{
			name: "bool then value embedded",
			args: []string{"-vo/tmp/x"},
			want: parsedArgs{Flags: []parsedFlag{{Flag: "-v", Kind: "bool"}, {Flag: "-o", Value: "/tmp/x", Kind: "value"}}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, errKind := parseCommandArgs(tc.args, spec, false)
			if errKind != tc.wantErr {
				t.Fatalf("parseCommandArgs(%v) error = %q, want %q", tc.args, errKind, tc.wantErr)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("parseCommandArgs(%v) = %+v, want %+v", tc.args, got, tc.want)
			}
		})
	}
}

func TestParseCommandArgsPositionalAndGNU(t *testing.T) {
	spec := FlagSet{
		ValueFlags: []string{"-o", "--output"},
		BoolFlags:  []string{"-v", "--verbose"},
	}
	cases := []struct {
		name    string
		args    []string
		want    parsedArgs
		wantErr string
	}{
		{
			name: "options permuted around operands",
			args: []string{"file1", "-v", "file2"},
			want: parsedArgs{
				Pos:   []string{"file1", "file2"},
				Flags: []parsedFlag{{Flag: "-v", Kind: "bool"}},
			},
		},
		{
			name: "value consumes positional",
			args: []string{"file1", "--output", "file2"},
			want: parsedArgs{
				Pos:   []string{"file1"},
				Flags: []parsedFlag{{Flag: "--output", Value: "file2", Kind: "value"}},
			},
		},
		{
			name: "single dash is operand",
			args: []string{"-", "-v"},
			want: parsedArgs{
				Pos:   []string{"-"},
				Flags: []parsedFlag{{Flag: "-v", Kind: "bool"}},
			},
		},
		{
			name: "double dash stops options",
			args: []string{"--", "-v", "--", "--output"},
			want: parsedArgs{Pos: []string{"-v", "--", "--output"}},
		},
		{
			name: "double dash consumed as value is not separator",
			args: []string{"--output", "--", "-v"},
			want: parsedArgs{
				Flags: []parsedFlag{
					{Flag: "--output", Value: "--", Kind: "value"},
					{Flag: "-v", Kind: "bool"},
				},
			},
		},
		{
			name: "long value equals keeps operands",
			args: []string{"--output=/tmp/x", "file"},
			want: parsedArgs{
				Pos:   []string{"file"},
				Flags: []parsedFlag{{Flag: "--output", Value: "/tmp/x", Kind: "value"}},
			},
		},
		{
			name:    "missing long value",
			args:    []string{"file", "--output"},
			want:    parsedArgs{Pos: []string{"file"}},
			wantErr: "flag --output requires a value",
		},
		{
			name:    "unknown long keeps operands",
			args:    []string{"file", "--unknown"},
			want:    parsedArgs{Pos: []string{"file"}},
			wantErr: "unknown flag --unknown",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, errKind := parseCommandArgs(tc.args, spec, false)
			if errKind != tc.wantErr {
				t.Fatalf("parseCommandArgs(%v) error = %q, want %q", tc.args, errKind, tc.wantErr)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("parseCommandArgs(%v) = %+v, want %+v", tc.args, got, tc.want)
			}
		})
	}
}

func TestParseCommandArgsModeOperand(t *testing.T) {
	spec := FlagSet{
		ValueFlags: []string{"--reference"},
		BoolFlags:  []string{"-x", "-R", "-v"},
	}
	cases := []struct {
		name        string
		args        []string
		modeOperand bool
		want        parsedArgs
		wantErr     string
	}{
		{
			name:        "symbolic mode as first operand",
			args:        []string{"-x", "/tmp/x"},
			modeOperand: true,
			want:        parsedArgs{Pos: []string{"-x", "/tmp/x"}},
		},
		{
			name:        "mode only for first positional",
			args:        []string{"-x", "-x", "/tmp/x"},
			modeOperand: true,
			want: parsedArgs{
				Pos:   []string{"-x", "/tmp/x"},
				Flags: []parsedFlag{{Flag: "-x", Kind: "bool"}},
			},
		},
		{
			name:        "clause list symbolic mode",
			args:        []string{"-x,+x", "/tmp/x"},
			modeOperand: true,
			want:        parsedArgs{Pos: []string{"-x,+x", "/tmp/x"}},
		},
		{
			name:        "invalid symbolic clause falls to cluster",
			args:        []string{"-x,go-x", "/tmp/x"},
			modeOperand: true,
			want:        parsedArgs{Flags: []parsedFlag{{Flag: "-x", Kind: "bool"}}},
			wantErr:     "unknown flag -, in -x,go-x",
		},
		{
			name:        "uppercase recursive not symbolic",
			args:        []string{"-R", "/tmp/x"},
			modeOperand: true,
			want: parsedArgs{
				Pos:   []string{"/tmp/x"},
				Flags: []parsedFlag{{Flag: "-R", Kind: "bool"}},
			},
		},
		{
			name:        "plain symbolic mode is operand",
			args:        []string{"u+x", "/tmp/x"},
			modeOperand: true,
			want:        parsedArgs{Pos: []string{"u+x", "/tmp/x"}},
		},
		{
			name:        "mode operand disabled parses flag",
			args:        []string{"-x", "/tmp/x"},
			modeOperand: false,
			want: parsedArgs{
				Pos:   []string{"/tmp/x"},
				Flags: []parsedFlag{{Flag: "-x", Kind: "bool"}},
			},
		},
		{
			name:        "mode operand only while no operands",
			args:        []string{"file", "-x", "/tmp"},
			modeOperand: true,
			want: parsedArgs{
				Pos:   []string{"file", "/tmp"},
				Flags: []parsedFlag{{Flag: "-x", Kind: "bool"}},
			},
		},
		{
			name:        "value flag before mode",
			args:        []string{"--reference", "/etc/passwd", "/tmp/x"},
			modeOperand: true,
			want: parsedArgs{
				Pos:   []string{"/tmp/x"},
				Flags: []parsedFlag{{Flag: "--reference", Value: "/etc/passwd", Kind: "value"}},
			},
		},
		{
			name:        "double dash disables mode operand",
			args:        []string{"--", "-x", "/tmp"},
			modeOperand: true,
			want:        parsedArgs{Pos: []string{"-x", "/tmp"}},
		},
		{
			name:        "single dash operand",
			args:        []string{"-", "/tmp/x"},
			modeOperand: true,
			want:        parsedArgs{Pos: []string{"-", "/tmp/x"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, errKind := parseCommandArgs(tc.args, spec, tc.modeOperand)
			if errKind != tc.wantErr {
				t.Fatalf("parseCommandArgs(%v, mode=%v) error = %q, want %q", tc.args, tc.modeOperand, errKind, tc.wantErr)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("parseCommandArgs(%v, mode=%v) = %+v, want %+v", tc.args, tc.modeOperand, got, tc.want)
			}
		})
	}
}

func TestParsedArgsAccessors(t *testing.T) {
	parsed := parsedArgs{Flags: []parsedFlag{
		{Flag: "-v", Kind: "bool"},
		{Flag: "--out", Value: "/a", Kind: "value"},
		{Flag: "--mode", Kind: "optional"},
		{Flag: "--out", Value: "/b", Kind: "value"},
	}}
	if !parsed.hasFlag("-v") || !parsed.hasFlag("--out") || !parsed.hasFlag("--mode", "-v") {
		t.Fatalf("hasFlag missed present flags: %+v", parsed.Flags)
	}
	if parsed.hasFlag("-x", "--none") {
		t.Fatalf("hasFlag matched absent flag: %+v", parsed.Flags)
	}
	if !parsed.hasBool("-v") || parsed.hasBool("--out") || parsed.hasBool("--mode") {
		t.Fatalf("hasBool mismatch: %+v", parsed.Flags)
	}
	if value, ok := parsed.lastValue("--out"); !ok || value != "/b" {
		t.Fatalf("lastValue(--out) = %q, %v; want /b, true", value, ok)
	}
	if value, ok := parsed.lastValue("--mode"); !ok || value != "" {
		t.Fatalf("lastValue(--mode) = %q, %v; want empty, true", value, ok)
	}
	if value, ok := parsed.lastValue("--out", "--mode"); !ok || value != "/b" {
		t.Fatalf("lastValue(--out,--mode) = %q, %v; want /b, true", value, ok)
	}
	if value, ok := parsed.lastValue("-v"); ok || value != "" {
		t.Fatalf("lastValue(-v) = %q, %v; want empty, false", value, ok)
	}
	if got := parsed.allValues("--out"); !reflect.DeepEqual(got, []string{"/a", "/b"}) {
		t.Fatalf("allValues(--out) = %v", got)
	}
	if got := parsed.allValues("--mode"); !reflect.DeepEqual(got, []string{""}) {
		t.Fatalf("allValues(--mode) = %v", got)
	}
	if got := parsed.allValues("-v"); got != nil {
		t.Fatalf("allValues(-v) = %v, want nil", got)
	}
	if got := parsed.allValues("--out", "--mode"); !reflect.DeepEqual(got, []string{"/a", "", "/b"}) {
		t.Fatalf("allValues(--out,--mode) = %v", got)
	}
}

func TestFlagSetMatching(t *testing.T) {
	spec := FlagSet{
		ValueFlags:         []string{"--output", "--both-value"},
		OptionalValueFlags: []string{"--backup", "--both"},
		BoolFlags:          []string{"--verbose", "--version", "--both-value", "--both"},
	}
	if got := spec.kind("--backup"); got != "optional" {
		t.Fatalf("kind(--backup) = %q", got)
	}
	if got := spec.kind("--both"); got != "optional" {
		t.Fatalf("kind(--both) = %q, want optional precedence", got)
	}
	if got := spec.kind("--both-value"); got != "value" {
		t.Fatalf("kind(--both-value) = %q, want value precedence over bool", got)
	}
	if got := spec.kind("--verbose"); got != "bool" {
		t.Fatalf("kind(--verbose) = %q", got)
	}
	if got := spec.kind("--missing"); got != "" {
		t.Fatalf("kind(--missing) = %q", got)
	}
	if got := spec.allFlags(); !reflect.DeepEqual(got, []string{
		"--output", "--both-value", "--backup", "--both",
		"--verbose", "--version", "--both-value", "--both",
	}) {
		t.Fatalf("allFlags() = %v", got)
	}
	cases := []struct {
		name      string
		input     string
		wantFlag  string
		wantKind  string
		wantMatch bool
	}{
		{"exact", "--output", "--output", "value", true},
		{"unique prefix", "--out", "--output", "value", true},
		{"ambiguous prefix", "--ver", "", "", false},
		{"ambiguous duplicate", "--bo", "", "", false},
		{"unknown", "--nope", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			flag, kind, ok := spec.matchLongFlag(tc.input)
			if flag != tc.wantFlag || kind != tc.wantKind || ok != tc.wantMatch {
				t.Fatalf("matchLongFlag(%q) = %q, %q, %v; want %q, %q, %v",
					tc.input, flag, kind, ok, tc.wantFlag, tc.wantKind, tc.wantMatch)
			}
		})
	}
}
