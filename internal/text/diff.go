package text

import (
	"slices"
	"strings"
)

// maxDiffLines bounds the lines of a file that are compared.
const maxDiffLines = 2000

// Diff returns the lines that differ between two texts. Each starts with "-" or "+".
func Diff(before, after string) []string { return diff(lines(before), lines(after)) }

// Same reports whether two texts have the same lines for Diff, which takes far less time.
func Same(a, b string) bool { return slices.Equal(lines(a), lines(b)) }

// Line is a line of two texts, with its number in each. A number is zero if that text does not have
// the line.
type Line struct {
	Before, After int
	Text          string
}

// Compare returns the lines that differ between two texts, and as many around them as context says.
// changed is how many of them differ. An end of a line in another style is no difference.
func Compare(before, after string, context int) (list []Line, changed int) {
	a, b := split(before), split(after)
	start, enda, endb := 0, len(a), len(b)
	for start < enda && start < endb && a[start] == b[start] {
		start++
	}
	for enda > start && endb > start && a[enda-1] == b[endb-1] {
		enda, endb = enda-1, endb-1
	}
	var same []int
	if (enda-start)*(endb-start) <= maxDiffLines*maxDiffLines {
		same = matches(a[start:enda], b[start:endb])
	} // If it is longer, all of it counts as different.
	all := make([]Line, 0, len(a)+endb-start)
	for i := range start {
		all = append(all, Line{i + 1, i + 1, a[i]})
	}
	next := start
	add := func(until int) {
		for ; next < until; next++ {
			all = append(all, Line{0, next + 1, b[next]})
		}
	}
	for i := start; i < enda; i++ {
		if same == nil || same[i-start] < 0 {
			all = append(all, Line{i + 1, 0, a[i]})
			continue
		}
		add(start + same[i-start])
		next++
		all = append(all, Line{i + 1, next, a[i]})
	}
	add(endb)
	for i := enda; i < len(a); i++ {
		all = append(all, Line{i + 1, i + 1 + endb - enda, a[i]})
	}
	until := 0
	for i, line := range all {
		if line.Before > 0 && line.After > 0 {
			continue
		}
		changed++
		list = append(list, all[max(until, i-context):max(until, min(i+context+1, len(all)))]...)
		until = max(until, min(i+context+1, len(all)))
	}
	return list, changed
}

// Distance returns how many lines differ between two texts, together with those that Diff
// leaves out because they only look different.
func Distance(before, after string) int {
	a, b := split(before), split(after)
	return len(diff(a[:min(len(a), maxDiffLines)], b[:min(len(b), maxDiffLines)]))
}

// split returns all lines of a text, however it ends them.
func split(text string) []string {
	return strings.Split(strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n"), "\n")
}

func diff(a, b []string) []string {
	var result []string
	j := 0
	add := func(until int) {
		for ; j < until; j++ {
			result = append(result, "+"+b[j])
		}
	}
	for i, match := range matches(a, b) {
		if match < 0 {
			result = append(result, "-"+a[i])
			continue
		}
		add(match)
		j++
	}
	add(len(b))
	return result
}

// Merge makes the changes from one text to another in a third one, which also comes from the
// first. What both have changed stays as it is in the third one, and the lines that differ
// there come back too, as Diff shows them.
func Merge(before, after, own string) (merged string, conflicts []string) {
	base, theirs, ours := split(before), split(after), split(own)
	if max(len(base), len(theirs), len(ours)) > maxDiffLines {
		return own, Diff(before, after)
	}
	inTheirs, inOurs := matches(base, theirs), matches(base, ours)
	var result []string
	i, t, o := 0, 0, 0
	// part takes what is between two lines that are the same in all texts.
	part := func(base, theirs, ours []string) {
		switch {
		case slices.Equal(ours, base):
			result = append(result, theirs...)
		case slices.Equal(theirs, base) || slices.Equal(theirs, ours):
			result = append(result, ours...)
		default:
			result = append(result, ours...)
			conflicts = append(conflicts, diff(base, theirs)...)
		}
	}
	for k := range base {
		if inTheirs[k] < 0 || inOurs[k] < 0 {
			continue
		}
		part(base[i:k], theirs[t:inTheirs[k]], ours[o:inOurs[k]])
		result = append(result, base[k])
		i, t, o = k+1, inTheirs[k]+1, inOurs[k]+1
	}
	part(base[i:], theirs[t:], ours[o:])
	return strings.Join(result, "\n") + "\n", conflicts
}

// matches returns for each line of a which one of b is the same in the longest common part of
// both, or -1.
func matches(a, b []string) []int {
	result := make([]int, len(a))
	for i := range result {
		result[i] = -1
	}
	// Most changes are small. The comparison below takes the product of both lengths.
	start, enda, endb := 0, len(a), len(b)
	for ; start < enda && start < endb && a[start] == b[start]; start++ {
		result[start] = start
	}
	for ; enda > start && endb > start && a[enda-1] == b[endb-1]; enda, endb = enda-1, endb-1 {
		result[enda-1] = endb - 1
	}
	// common[i][j] is the length of the longest common part of what follows after i and j.
	common := make([][]int, enda-start+1)
	for i := range common {
		common[i] = make([]int, endb-start+1)
	}
	for i := enda - 1; i >= start; i-- {
		for j := endb - 1; j >= start; j-- {
			row := common[i-start]
			if a[i] == b[j] {
				row[j-start] = common[i-start+1][j-start+1] + 1
			} else {
				row[j-start] = max(common[i-start+1][j-start], row[j-start+1])
			}
		}
	}
	for i, j := start, start; i < enda && j < endb; {
		switch {
		case a[i] == b[j]:
			result[i] = j
			i, j = i+1, j+1
		case common[i-start+1][j-start] >= common[i-start][j-start+1]:
			i++
		default:
			j++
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
