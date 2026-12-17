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
	violations, err := scanImports(root, modulePath)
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
	violations, err := scanImports(root, modulePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) != 2 {
		t.Fatalf("expected 2 violations, got %+v", violations)
	}
}

func scanImports(root, mod string) ([]violation, error) {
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
	if dir == "internal/agents/ops" || dir == "internal/agents/verify" || dir == "internal/agents/watcher" {
		return "agents/*", nil
	}
	if strings.HasPrefix(dir, "internal/channel/") {
		return "channel/*", nil
	}
	if strings.HasPrefix(dir, "internal/") {
		name := strings.TrimPrefix(dir, "internal/")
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
	if mod == "cmd" {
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
			(kind == "external" && imp == "mvdan.cc/sh/v3/syntax")
	case "target", "db":
		if kind == "internal" {
			return name == "domain" || name == "config"
		}
		return kind == "external" && (strings.HasPrefix(imp, "golang.org/x/crypto/ssh") ||
			strings.HasPrefix(imp, "github.com/pganalyze/pg_query_go") || strings.Contains(imp, "landlock"))
	case "store":
		if kind == "internal" {
			return name == "domain"
		}
		return kind == "external" && strings.HasPrefix(imp, "github.com/trash2bin/agentygo/store")
	case "planner", "executor":
		if kind != "internal" {
			return false
		}
		switch name {
		case "domain", "gate", "target", "journal", "memory", "store":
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
			case "domain", "prompts", "llm", "gate", "planner", "executor", "target", "journal", "memory", "sandbox":
				return true
			}
			return false
		}
		return kind == "external" && strings.HasPrefix(imp, "github.com/trash2bin/agentygo")
	case "llm":
		if kind == "internal" {
			return name == "config"
		}
		return kind == "external" && strings.HasPrefix(imp, "github.com/trash2bin/agentygo")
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
	if strings.HasPrefix(imp, modulePath+"/") {
		rel := strings.TrimPrefix(imp, modulePath+"/")
		if strings.HasPrefix(rel, "internal/") {
			return "internal", strings.TrimPrefix(rel, "internal/")
		}
		return "module", rel
	}
	first := strings.SplitN(imp, "/", 2)[0]
	if !strings.Contains(first, ".") {
		return "stdlib", imp
	}
	return "external", imp
}
