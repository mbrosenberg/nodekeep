package text

import "strings"

// maxDiffLines bounds the lines of a file that are compared.
const maxDiffLines = 2000

// Diff returns the lines that differ between two texts. Each starts with "-" or "+".
func Diff(before, after string) []string {
	a, b := lines(before), lines(after)
	// Most changes are small. The comparison below takes the product of both lengths.
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	// common[i][j] is the length of the longest common part of a[i:] and b[j:].
	common := make([][]int, len(a)+1)
	for i := range common {
		common[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}
	var result []string
	for i, j := 0, 0; i < len(a) || j < len(b); {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			i, j = i+1, j+1
		case j == len(b) || i < len(a) && common[i+1][j] >= common[i][j+1]:
			result, i = append(result, "-"+a[i]), i+1
		default:
			result, j = append(result, "+"+b[j]), j+1
		}
	}
	return result
}

func lines(text string) []string {
	var list []string
	for line := range strings.Lines(text) {
		if line = strings.TrimRight(line, " \r\n"); line != "" && len(list) < maxDiffLines {
			list = append(list, line)
		}
	}
	return list
}
