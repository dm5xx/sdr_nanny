package sunsdr

import (
	"slices"
	"testing"
)

func TestReorder(t *testing.T) {
	many, sorted := []int{65399}, []int{65399}
	for i := range 400 { // more than a turn of the ring, over the end of the counter, every pair swapped
		many, sorted = append(many, 65400+i^1), append(sorted, 65400+i)
	}
	var first []int
	for i := range 18 {
		first = append(first, i)
	}
	for _, c := range []struct {
		name     string
		in, want []int // -1: lost
		lost     int
	}{
		{"in order", []int{5, 6, 7}, []int{5, 6, 7}, 0},
		{"overtaken by six", []int{5, 7, 8, 9, 10, 11, 12, 6, 13}, []int{5, 6, 7, 8, 9, 10, 11, 12, 13}, 0},
		{"two late, twice, too late", []int{5, 8, 7, 7, 6, 9, 5}, []int{5, 6, 7, 8, 9}, 0},
		{"swapped pairs over the end of the counter", many, sorted, 0},
		{"waits for a missing one", []int{5, 7, 8}, []int{5}, 0},
		{"gives it up", []int{5, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22}, []int{5, -1, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22}, 1},
		{"gap longer than the window", []int{5, 30}, append([]int{5}, slices.Repeat([]int{-1}, 9)...), 9},
		{"counts anew a little lower", []int{150, 151, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}, []int{150, 151, 15, 16}, 0},
		{"long outage", []int{5, 400, 401}, []int{5, 400, 401}, 394},
		{"one far too late", []int{1000, 1001, 700, 1002}, []int{1000, 1001, 1002}, 0},
		{"counts anew", append([]int{5000, 5002}, first[:18]...), []int{5000, 5002, 15, 16, 17}, 0},
	} {
		var o reorder
		var got []int
		for _, s := range c.in {
			b := []byte{byte(s), byte(s >> 8), byte(s >> 16)}
			o.put(uint16(s), b, func(p []byte) {
				if p == nil {
					got = append(got, -1)
				} else {
					got = append(got, int(p[0])|int(p[1])<<8|int(p[2])<<16)
				}
			})
			clear(b) // the caller uses it again
		}
		if !slices.Equal(got, c.want) || o.lost != c.lost {
			t.Errorf("%s: %v, lost %d", c.name, got, o.lost)
		}
	}
	var o reorder
	n := 0
	count := func([]byte) { n++ }
	o.put(9, []byte{1}, count)
	o.put(11, []byte{1}, count)
	o.drop()
	if o.put(100, []byte{1}, count); n != 2 || o.lost != 0 {
		t.Errorf("after a transmission: %d handed on, %d lost", n, o.lost)
	}
}
