package merge

import (
	"math/rand/v2"
	"testing"
)

// allLCS lists every longest common subsequence of a and b as sets of
// matched pairs, by brute force: the reference essential is checked against.
func allLCS(a, b []int) [][][2]int {
	best := 0
	var all [][][2]int
	var walk func(i, j int, acc [][2]int)
	walk = func(i, j int, acc [][2]int) {
		if len(acc) > best {
			best, all = len(acc), nil
		}
		if len(acc) == best {
			all = append(all, append([][2]int(nil), acc...))
		}
		for x := i; x < len(a); x++ {
			for y := j; y < len(b); y++ {
				if a[x] == b[y] {
					walk(x+1, y+1, append(acc, [2]int{x, y}))
				}
			}
		}
	}
	walk(0, 0, nil)
	var out [][][2]int
	for _, s := range all {
		if len(s) == best {
			out = append(out, s)
		}
	}
	return out
}

// essential must return exactly the pairs every longest common subsequence
// contains.
func TestEssentialIsWhatEveryLongestCommonSubsequenceKeeps(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(13, 17))
	for round := range 3000 {
		a := make([]int, rng.IntN(7))
		b := make([]int, rng.IntN(7))
		k := 1 + rng.IntN(3)
		for i := range a {
			a[i] = rng.IntN(k)
		}
		for i := range b {
			b[i] = rng.IntN(k)
		}
		count := map[[2]int]int{}
		sets := allLCS(a, b)
		for _, s := range sets {
			for _, p := range s {
				count[p]++
			}
		}
		want := make([]int, len(a))
		for i := range want {
			want[i] = -1
		}
		if len(sets) > 0 && len(sets[0]) > 0 {
			for p, n := range count {
				if n == len(sets) {
					want[p[0]] = p[1]
				}
			}
		}
		got := essential(a, b)
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("round %d: essential(%v, %v) = %v, want %v", round, a, b, got, want)
			}
		}
	}
}
