package main

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const modulePath = "github.com/trash2bin/night-shift-agent"

type violation struct {
	file   string
	module string
	imp    string
}

func TestImportRules(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	violations, err := scanImports(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range violations {
		t.Errorf("%s: module %q must not import %q", v.file, v.module, v.imp)
	}
}

func TestImportRulesDetectViolation(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"internal/domain/bad.go":        "package domain\nimport _ \"github.com/trash2bin/agentygo\"\n",
		"internal/channel/cli/bad.go":   "package cli\nimport _ \"github.com/trash2bin/night-shift-agent/internal/agents/ops\"\n",
		"internal/orchestrator/good.go": "package orchestrator\nimport _ \"github.com/trash2bin/night-shift-agent/internal/domain\"\n",
		"internal/db/bad.go":            "package db\nimport _ \"github.com/trash2bin/night-shift-agent/internal/executor\"\n",
		"internal/planner/good.go":      "package planner\nimport _ \"github.com/trash2bin/night-shift-agent/internal/db\"\n",
		"internal/agents/ops/good.go":   "package ops\nimport _ \"github.com/trash2bin/night-shift-agent/internal/db\"\n",
	}
	for rel, body := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	violations, err := scanImports(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) != 3 {
		t.Fatalf("expected 3 violations, got %+v", violations)
	}
}

func scanImports(root string) ([]violation, error) {
	var violations []violation
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "vendor" || name == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		modName, err := moduleOf(filepath.ToSlash(filepath.Dir(rel)))
		if err != nil {
			return err
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if !importAllowed(modName, imp) {
				violations = append(violations, violation{file: filepath.ToSlash(rel), module: modName, imp: imp})
			}
		}
		return nil
	})
	return violations, err
}

func moduleOf(dir string) (string, error) {
	if dir == "cmd/agent" {
		return "cmd", nil
	}
	if strings.HasPrefix(dir, "internal/agents/") {
		return "agents/*", nil
	}
	if strings.HasPrefix(dir, "test/") {
		return "test", nil
	}
	if _, ok := strings.CutPrefix(dir, "internal/channel/"); ok {
		return "channel/*", nil
	}
	if name, ok := strings.CutPrefix(dir, "internal/"); ok {
		if strings.Contains(name, "/") {
			return "", &unknownModuleError{dir: dir}
		}
		switch name {
		case "config", "logging", "domain", "journal", "store", "gate", "target", "db",
			"planner", "executor", "orchestrator", "memory", "prompts", "llm", "sandbox":
			return name, nil
		}
	}
	return "", &unknownModuleError{dir: dir}
}

type unknownModuleError struct{ dir string }

func (e *unknownModuleError) Error() string { return "unknown module directory: " + e.dir }

func importAllowed(mod, imp string) bool {
	if mod == "cmd" || mod == "test" {
		return true
	}
	kind, name := classify(imp)
	if kind == "internal" && name == "logging" {
		return mod != "logging"
	}
	if kind == "stdlib" {
		return true
	}
	switch mod {
	case "domain", "config", "logging":
		return false
	case "journal", "memory":
		return kind == "internal" && name == "domain"
	case "gate":
		return (kind == "internal" && name == "domain") ||
			(kind == "external" && (imp == "mvdan.cc/sh/v3/syntax" || imp == "github.com/tidwall/jsonc"))
	case "target":
		if kind == "internal" {
			return name == "domain" || name == "config"
		}
		return kind == "external" && (strings.HasPrefix(imp, "golang.org/x/crypto/ssh") ||
			strings.Contains(imp, "landlock"))
	case "db":
		if kind == "internal" {
			return name == "domain" || name == "config" || name == "target"
		}
		return kind == "external" && (strings.HasPrefix(imp, "github.com/pganalyze/pg_query_go") ||
			strings.HasPrefix(imp, "google.golang.org/protobuf"))
	case "store":
		if kind == "internal" {
			return name == "domain"
		}
		return kind == "external" && (imp == "github.com/trash2bin/agentygo/core" ||
			strings.HasPrefix(imp, "github.com/trash2bin/agentygo/store"))
	case "planner", "executor":
		if kind != "internal" {
			return false
		}
		switch name {
		case "domain", "gate", "target", "journal", "memory", "store", "db":
			return true
		}
		return false
	case "sandbox":
		if kind == "internal" {
			return name == "domain"
		}
		return kind == "external" && strings.Contains(imp, "landlock")
	case "agents/*":
		if kind == "internal" {
			switch name {
			case "domain", "prompts", "llm", "gate", "planner", "executor", "target", "journal", "memory", "sandbox", "db", "agents/shared":
				return true
			}
			return false
		}
		return kind == "external" && strings.HasPrefix(imp, "github.com/trash2bin/agentygo")
	case "llm":
		if kind == "internal" {
			return name == "config"
		}
		// llm/openai ядра принимает *sdk.Client, поэтому адаптер конструирует его сам.
		return kind == "external" && (strings.HasPrefix(imp, "github.com/trash2bin/agentygo") ||
			imp == "github.com/openai/openai-go/v3" || strings.HasPrefix(imp, "github.com/openai/openai-go/v3/"))
	case "orchestrator":
		if kind == "module" {
			return false
		}
		if kind == "internal" {
			return !strings.HasPrefix(name, "channel")
		}
		return true
	case "channel/*":
		return kind == "internal" && (name == "domain" || name == "orchestrator")
	}
	return false
}

func classify(imp string) (kind, name string) {
	if rel, ok := strings.CutPrefix(imp, modulePath+"/"); ok {
		if name, ok := strings.CutPrefix(rel, "internal/"); ok {
			return "internal", name
		}
		return "module", rel
	}
	first, _, _ := strings.Cut(imp, "/")
	if !strings.Contains(first, ".") {
		return "stdlib", imp
	}
	return "external", imp
}
