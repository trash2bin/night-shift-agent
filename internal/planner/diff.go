// diff.go: построчный unified diff a/ b/ с контекстом и маркером отсутствия перевода строки.
package planner

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

const (
	diffContextLines = 3
	// Предохранитель от квадратичной памяти LCS на больших файлах: падаем в замену целиком.
	lcsCellLimit = 4_000_000
)

// Одна операция диффа: ' ' контекст, '-' удаление, '+' добавление.
type diffOp struct {
	kind byte
	text string
}

// Строит unified diff a/ b/ с тремя строками контекста; пустая строка, если отличий нет.
func unifiedDiff(filePath string, oldContent, newContent []byte) string {
	ops := diffOps(splitDiffLines(oldContent), splitDiffLines(newContent))
	context := diffContextLines
	ranges := hunkRanges(ops, context)
	if len(ranges) == 0 {
		return ""
	}
	clean := strings.TrimPrefix(filepath.ToSlash(filePath), "/")
	var out strings.Builder
	fmt.Fprintf(&out, "--- a/%s\n+++ b/%s\n", clean, clean)
	writeHunks(&out, ops, ranges)
	return out.String()
}

// redactedDiff показывает только новое содержимое чувствительного файла: старые строки
// не попадают в предпросмотр, потому что их чтение является секретом.
func redactedDiff(filePath string, newContent []byte) string {
	clean := strings.TrimPrefix(filepath.ToSlash(filePath), "/")
	var out strings.Builder
	fmt.Fprintf(&out, "--- a/%s\n+++ b/%s\n", clean, clean)
	lines := splitDiffLines(newContent)
	if len(lines) == 0 {
		out.WriteString("@@ -1 +0,0 @@\n-old content hidden\n")
		return out.String()
	}
	fmt.Fprintf(&out, "@@ -0,0 +1,%d @@\n", len(lines))
	for _, line := range lines {
		writeDiffLine(&out, diffOp{kind: '+', text: line})
	}
	return out.String()
}

// Делит содержимое на строки с сохранением переводов строк; последняя строка может быть без \n.
func splitDiffLines(content []byte) []string {
	if len(content) == 0 {
		return nil
	}
	lines := strings.SplitAfter(string(content), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func diffOps(a, b []string) []diffOp {
	if len(a)*len(b) > lcsCellLimit {
		return replaceAllOps(a, b)
	}
	table := lcsLengths(a, b)
	ops := make([]diffOp, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			ops = append(ops, diffOp{kind: ' ', text: a[i]})
			i++
			j++
		case table[i+1][j] >= table[i][j+1]:
			ops = append(ops, diffOp{kind: '-', text: a[i]})
			i++
		default:
			ops = append(ops, diffOp{kind: '+', text: b[j]})
			j++
		}
	}
	for ; i < len(a); i++ {
		ops = append(ops, diffOp{kind: '-', text: a[i]})
	}
	for ; j < len(b); j++ {
		ops = append(ops, diffOp{kind: '+', text: b[j]})
	}
	return ops
}

// lcsLengths возвращает таблицу длин НОП для суффиксов a[i:], b[j:].
func lcsLengths(a, b []string) [][]int {
	table := make([][]int, len(a)+1)
	for i := range table {
		table[i] = make([]int, len(b)+1)
	}
	for i := range slices.Backward(a) {
		for j := range slices.Backward(b) {
			if a[i] == b[j] {
				table[i][j] = table[i+1][j+1] + 1
			} else if table[i+1][j] >= table[i][j+1] {
				table[i][j] = table[i+1][j]
			} else {
				table[i][j] = table[i][j+1]
			}
		}
	}
	return table
}

func replaceAllOps(a, b []string) []diffOp {
	ops := make([]diffOp, 0, len(a)+len(b))
	for _, line := range a {
		ops = append(ops, diffOp{kind: '-', text: line})
	}
	for _, line := range b {
		ops = append(ops, diffOp{kind: '+', text: line})
	}
	return ops
}

// Границы хунков: изменения ближе 2*context строк объединяются, по краям добирается контекст.
func hunkRanges(ops []diffOp, context int) [][2]int {
	var changes []int
	for i, op := range ops {
		if op.kind != ' ' {
			changes = append(changes, i)
		}
	}
	if len(changes) == 0 {
		return nil
	}
	ranges := make([][2]int, 0)
	addRange := func(first, last int) {
		start := max(first-context, 0)
		end := min(last+1+context, len(ops))
		ranges = append(ranges, [2]int{start, end})
	}
	firstChange, lastChange := changes[0], changes[0]
	for _, idx := range changes[1:] {
		if idx-lastChange-1 <= 2*context {
			lastChange = idx
			continue
		}
		addRange(firstChange, lastChange)
		firstChange, lastChange = idx, idx
	}
	addRange(firstChange, lastChange)
	return ranges
}

func writeHunks(out *strings.Builder, ops []diffOp, ranges [][2]int) {
	oldPos, newPos := linePositions(ops)
	for _, r := range ranges {
		start, end := r[0], r[1]
		oldCount := oldPos[end] - oldPos[start]
		newCount := newPos[end] - newPos[start]
		oldStart := oldPos[start] + 1
		if oldCount == 0 {
			oldStart = oldPos[start]
		}
		newStart := newPos[start] + 1
		if newCount == 0 {
			newStart = newPos[start]
		}
		fmt.Fprintf(out, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
		for _, op := range ops[start:end] {
			writeDiffLine(out, op)
		}
	}
}

// linePositions[i] — число строк старого/нового файла перед операцией i.
func linePositions(ops []diffOp) (oldPos, newPos []int) {
	oldPos = make([]int, len(ops)+1)
	newPos = make([]int, len(ops)+1)
	for i, op := range ops {
		oldPos[i+1] = oldPos[i]
		newPos[i+1] = newPos[i]
		if op.kind != '+' {
			oldPos[i+1]++
		}
		if op.kind != '-' {
			newPos[i+1]++
		}
	}
	return oldPos, newPos
}

func writeDiffLine(out *strings.Builder, op diffOp) {
	out.WriteByte(op.kind)
	out.WriteString(op.text)
	if !strings.HasSuffix(op.text, "\n") {
		out.WriteString("\n\\ No newline at end of file\n")
	}
}
