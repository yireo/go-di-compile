package par

import "testing"

func TestMapKeepsOrder(t *testing.T) {
	SetJobs(8)
	defer SetJobs(0)
	in := make([]int, 1000)
	for i := range in {
		in[i] = i
	}
	out := Map(in, func(x int) int { return x * 2 })
	for i, v := range out {
		if v != i*2 {
			t.Fatalf("index %d: %d", i, v)
		}
	}
}

func TestFilterMap(t *testing.T) {
	out := FilterMap([]int{1, 2, 3, 4, 5}, func(x int) (int, bool) { return x * 10, x%2 == 1 })
	want := []int{10, 30, 50}
	if len(out) != len(want) {
		t.Fatalf("got %v", out)
	}
	for i := range want {
		if out[i] != want[i] {
			t.Fatalf("got %v", out)
		}
	}
}
