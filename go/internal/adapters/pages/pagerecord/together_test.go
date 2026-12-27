package pagerecord

import (
	"slices"
	"testing"
)

func TestTogether(t *testing.T) {
	var g Together[int]
	var got []int
	ended := make(chan bool)
	for n := range 200 {
		go func() {
			g.Do(&n, func(all []*int) {
				for _, v := range all {
					got = append(got, *v)
				}
			})
			ended <- true
		}()
	}
	for range 200 {
		<-ended
	}
	slices.Sort(got)
	for n := range 200 {
		if got[n] != n {
			t.Fatal(got)
		}
	}
	if len(got) != 200 || len(g.done) != 0 {
		t.Fatal(len(got), g.done)
	}
}
