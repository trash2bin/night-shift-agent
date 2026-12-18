// literals_test.go: страж контракта — длинные тексты для модели не живут литералами в коде агентов.
package prompts

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

const maxInlineTextRunes = 150

func TestAgentCodeKeepsOnlyShortTextLiterals(t *testing.T) {
	root := filepath.Join("..", "agents")
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, parseErr := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if parseErr != nil {
			return parseErr
		}
		ast.Inspect(file, func(node ast.Node) bool {
			lit, ok := node.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			value, unquoteErr := strconv.Unquote(lit.Value)
			if unquoteErr != nil {
				t.Errorf("%s: unquote %s: %v", path, lit.Value, unquoteErr)
				return true
			}
			multiline := strings.Contains(value, "\n") && strings.TrimSpace(value) != ""
			if multiline || utf8.RuneCountInString(value) > maxInlineTextRunes {
				t.Errorf("%s: long inline text literal (%d runes): move it to internal/prompts/*.tmpl", path, utf8.RuneCountInString(value))
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
