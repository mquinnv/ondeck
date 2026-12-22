package main

import "testing"

func TestSwFindPRRank(t *testing.T) {
	for _, c := range []struct {
		pr   int
		q    string
		want int
	}{
		{123, "123", 0},
		{123, "#123", 0},
		{123, "#12", 1},
		{123, "12", 1},
		{123, "23", -1},
		{123, "#", 3},
		{0, "#", -1},
		{0, "1", -1},
		{123, "#a", -1},
		{123, "", -1},
	} {
		if got := swFindPRRank(c.pr, c.q); got != c.want {
			t.Errorf("swFindPRRank(%d, %q) = %d, want %d", c.pr, c.q, got, c.want)
		}
	}
}
