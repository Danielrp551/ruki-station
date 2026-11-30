package merge

// maxCells bounds the dynamic programming behind essential: two tables of
// this many cells, two bytes each, 36 MB at most, held only while one file
// merges. That is about 3,000 lines on each side; the longest memory file on
// the machine this was measured on had 2,599. Larger files get no anchors, so
// any edit on both sides of them conflicts.
const maxCells = 9_000_000

// essential maps each line of a to the line of b it is matched with in every
// longest common subsequence of a and b, or -1 when some longest common
// subsequence leaves it unmatched or matches it elsewhere.
//
// Every minimal diff of a and b keeps exactly those pairs, whatever choices
// it makes between equally good alignments, so a merge that separates edits
// only at them depends on no such choice. The test is exact: with F the
// longest common subsequence of the prefixes before a pair and B of the
// suffixes after it, a pair of equal lines is on some longest common
// subsequence when F + 1 + B is the whole length, and every longest common
// subsequence takes exactly one such pair with each value of F, so a pair is
// on all of them when it is the only one with its F.
func essential(a, b []int) []int {
	n, m := len(a), len(b)
	out := make([]int, n)
	for i := range out {
		out[i] = -1
	}
	if n == 0 || m == 0 || n*m > maxCells {
		return out
	}
	w := m + 1
	// Cell i*w+j of fwd holds the length of the longest common subsequence
	// of the first i lines of a and the first j of b; of bwd, of the lines
	// from i and from j on.
	fwd := make([]uint16, (n+1)*w)
	for i := 1; i <= n; i++ {
		for j := 1; j <= m; j++ {
			switch {
			case a[i-1] == b[j-1]:
				fwd[i*w+j] = fwd[(i-1)*w+j-1] + 1
			case fwd[(i-1)*w+j] >= fwd[i*w+j-1]:
				fwd[i*w+j] = fwd[(i-1)*w+j]
			default:
				fwd[i*w+j] = fwd[i*w+j-1]
			}
		}
	}
	bwd := make([]uint16, (n+1)*w)
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			switch {
			case a[i] == b[j]:
				bwd[i*w+j] = bwd[(i+1)*w+j+1] + 1
			case bwd[(i+1)*w+j] >= bwd[i*w+j+1]:
				bwd[i*w+j] = bwd[(i+1)*w+j]
			default:
				bwd[i*w+j] = bwd[i*w+j+1]
			}
		}
	}
	total := fwd[n*w+m]
	type pair struct{ i, j int }
	byLevel := make([][]pair, total)
	for i := range n {
		for j := range m {
			if a[i] == b[j] && fwd[i*w+j]+1+bwd[(i+1)*w+j+1] == total {
				k := fwd[i*w+j]
				if len(byLevel[k]) < 2 {
					byLevel[k] = append(byLevel[k], pair{i, j})
				}
			}
		}
	}
	for _, ps := range byLevel {
		if len(ps) == 1 {
			out[ps[0].i] = ps[0].j
		}
	}
	return out
}
