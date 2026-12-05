package rest

import "testing"

// Scale-robustness fix (2026-12-05): GetPodLogs accepted any user-supplied
// `tail` value with no maximum — ?tail=99999999 would stream a verbose
// container's entire log history in one request. clampTailLines bounds it.
func TestClampTailLines(t *testing.T) {
	cases := []struct {
		name string
		in   int64
		want int64
	}{
		{"zero (unset) stays zero", 0, 0},
		{"within range unchanged", 500, 500},
		{"exactly at cap unchanged", maxTailLines, maxTailLines},
		{"over cap clamped", 99999999, maxTailLines},
		{"one over cap clamped", maxTailLines + 1, maxTailLines},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := clampTailLines(c.in); got != c.want {
				t.Errorf("clampTailLines(%d) = %d, want %d", c.in, got, c.want)
			}
		})
	}
}
