package workspace

import (
	"fmt"
	"strings"
)

// diffContext is the number of unchanged lines kept around each hunk.
const diffContext = 3

// maxDiffCells bounds the quadratic LCS table. Larger files fall back to a
// whole-file replacement hunk so memory stays predictable.
const maxDiffCells = 4_000_000

type diffOp struct {
	kind int // 0 unchanged, -1 deletion, 1 insertion
	text string
}

// unifiedPatch renders a unified diff between two byte slices. Binary
// content is rejected by the caller; this function only handles text.
func unifiedPatch(oldName, newName string, before, after []byte) string {
	oldText := string(before)
	newText := string(after)
	if oldText == newText {
		return ""
	}
	oldLines := splitLines(oldText)
	newLines := splitLines(newText)

	var ops []diffOp
	if len(oldLines)*len(newLines) > maxDiffCells {
		for _, line := range oldLines {
			ops = append(ops, diffOp{kind: -1, text: line})
		}
		for _, line := range newLines {
			ops = append(ops, diffOp{kind: 1, text: line})
		}
	} else {
		ops = lcsOps(oldLines, newLines)
	}
	if len(ops) == 0 {
		return ""
	}
	return renderUnified(oldName, newName, ops)
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// lcsOps computes the longest-common-subsequence edit script.
func lcsOps(oldLines, newLines []string) []diffOp {
	n, m := len(oldLines), len(newLines)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if oldLines[i] == newLines[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	ops := make([]diffOp, 0, n+m)
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case oldLines[i] == newLines[j]:
			ops = append(ops, diffOp{kind: 0, text: oldLines[i]})
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			ops = append(ops, diffOp{kind: -1, text: oldLines[i]})
			i++
		default:
			ops = append(ops, diffOp{kind: 1, text: newLines[j]})
			j++
		}
	}
	for ; i < n; i++ {
		ops = append(ops, diffOp{kind: -1, text: oldLines[i]})
	}
	for ; j < m; j++ {
		ops = append(ops, diffOp{kind: 1, text: newLines[j]})
	}
	return ops
}

func renderUnified(oldName, newName string, ops []diffOp) string {
	include := make([]bool, len(ops))
	for i, op := range ops {
		if op.kind == 0 {
			continue
		}
		start := i - diffContext
		if start < 0 {
			start = 0
		}
		end := i + diffContext
		if end >= len(ops) {
			end = len(ops) - 1
		}
		for k := start; k <= end; k++ {
			include[k] = true
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", oldName, newName)
	oldLine, newLine := 1, 1
	for i := 0; i < len(ops); {
		if !include[i] {
			if ops[i].kind == 0 {
				oldLine++
				newLine++
			}
			i++
			continue
		}
		j := i
		for j < len(ops) && include[j] {
			j++
		}
		oldCount, newCount := 0, 0
		for _, op := range ops[i:j] {
			switch op.kind {
			case 0:
				oldCount++
				newCount++
			case -1:
				oldCount++
			case 1:
				newCount++
			}
		}
		fmt.Fprintf(&b, "@@ -%s +%s @@\n", hunkRange(oldLine, oldCount), hunkRange(newLine, newCount))
		for _, op := range ops[i:j] {
			switch op.kind {
			case 0:
				b.WriteString(" " + op.text + "\n")
			case -1:
				b.WriteString("-" + op.text + "\n")
			case 1:
				b.WriteString("+" + op.text + "\n")
			}
		}
		oldLine += oldCount
		newLine += newCount
		i = j
	}
	return b.String()
}

func hunkRange(start, count int) string {
	if count == 0 {
		return fmt.Sprintf("%d,0", start-1)
	}
	if count == 1 {
		return fmt.Sprintf("%d", start)
	}
	return fmt.Sprintf("%d,%d", start, count)
}
