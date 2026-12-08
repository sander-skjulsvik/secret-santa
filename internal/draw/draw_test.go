package draw

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
)

func seeded(seed uint64) *rand.Rand {
	return rand.New(rand.NewPCG(seed, seed^0x5eed))
}

// checkLoop fails the test unless picks form one loop through everyone that
// keeps couples apart.
func checkLoop(t *testing.T, ids []int64, partners map[int64]int64, picks map[int64]int64) {
	t.Helper()
	if len(picks) != len(ids) {
		t.Fatalf("got %d picks for %d people", len(picks), len(ids))
	}
	received := map[int64]bool{}
	for giver, receiver := range picks {
		if !slices.Contains(ids, giver) || !slices.Contains(ids, receiver) {
			t.Fatalf("pick %d → %d names someone outside the draw", giver, receiver)
		}
		if giver == receiver {
			t.Fatalf("%d drew themselves", giver)
		}
		if partners[giver] == receiver {
			t.Fatalf("%d drew their partner %d", giver, receiver)
		}
		if received[receiver] {
			t.Fatalf("%d was drawn twice", receiver)
		}
		received[receiver] = true
	}
	// Follow the loop from one person: it must visit everyone before returning.
	start := ids[0]
	seen := 0
	for at := start; ; {
		at = picks[at]
		seen++
		if at == start {
			break
		}
		if seen > len(ids) {
			t.Fatal("the picks never return to the start")
		}
	}
	if seen != len(ids) {
		t.Fatalf("the loop through %d has %d people, want all %d", start, seen, len(ids))
	}
}

func couples(pairs ...[2]int64) map[int64]int64 {
	m := map[int64]int64{}
	for _, p := range pairs {
		m[p[0]] = p[1]
		m[p[1]] = p[0]
	}
	return m
}

func TestLoopIsOneLoopThatKeepsCouplesApart(t *testing.T) {
	tests := []struct {
		name     string
		ids      []int64
		partners map[int64]int64
	}{
		{"three, no couples", []int64{1, 2, 3}, nil},
		{"four, two couples", []int64{1, 2, 3, 4}, couples([2]int64{1, 2}, [2]int64{3, 4})},
		{"five, one couple", []int64{10, 20, 30, 40, 50}, couples([2]int64{10, 50})},
		{"twelve, everyone in a couple", []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12},
			couples([2]int64{1, 2}, [2]int64{3, 4}, [2]int64{5, 6}, [2]int64{7, 8}, [2]int64{9, 10}, [2]int64{11, 12})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for seed := range uint64(200) {
				picks, err := Loop(tt.ids, tt.partners, seeded(seed))
				if err != nil {
					t.Fatalf("seed %d: %v", seed, err)
				}
				checkLoop(t, tt.ids, tt.partners, picks)
			}
		})
	}
}

func TestLoopDoesNotChangeItsInput(t *testing.T) {
	ids := []int64{4, 2, 3, 1}
	if _, err := Loop(ids, nil, seeded(1)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids, []int64{4, 2, 3, 1}) {
		t.Fatalf("ids changed to %v", ids)
	}
}

// With five people and no couples there are 4! = 24 loops. Every one of them
// should come up, about equally often.
func TestLoopPicksEveryLoopAboutEquallyOften(t *testing.T) {
	ids := []int64{1, 2, 3, 4, 5}
	const runs = 24_000
	counts := map[string]int{}
	r := seeded(42)
	for range runs {
		picks, err := Loop(ids, nil, r)
		if err != nil {
			t.Fatal(err)
		}
		counts[fmt.Sprint(picks[1], picks[2], picks[3], picks[4], picks[5])]++
	}
	if len(counts) != 24 {
		t.Fatalf("saw %d different loops, want 24", len(counts))
	}
	for loop, n := range counts {
		// Expect 1000 each; ±200 is more than six standard deviations.
		if n < 800 || n > 1200 {
			t.Errorf("loop %s came up %d times, want about 1000", loop, n)
		}
	}
}

func TestLoopFailsLoudly(t *testing.T) {
	tests := []struct {
		name     string
		ids      []int64
		partners map[int64]int64
		want     error
	}{
		{"nobody", nil, nil, ErrTooFew},
		{"two people", []int64{1, 2}, nil, ErrTooFew},
		{"three people with a couple", []int64{1, 2, 3}, couples([2]int64{1, 2}), ErrImpossible},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Loop(tt.ids, tt.partners, seeded(1)); !errors.Is(err, tt.want) {
				t.Fatalf("got %v, want %v", err, tt.want)
			}
		})
	}
}

func TestLoopRejectsBadInput(t *testing.T) {
	tests := []struct {
		name     string
		ids      []int64
		partners map[int64]int64
	}{
		{"someone twice", []int64{1, 2, 2, 3}, nil},
		{"own partner", []int64{1, 2, 3, 4}, map[int64]int64{1: 1}},
		{"partner outside the draw", []int64{1, 2, 3, 4}, couples([2]int64{1, 9})},
		{"one-sided couple", []int64{1, 2, 3, 4}, map[int64]int64{1: 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Loop(tt.ids, tt.partners, seeded(1)); err == nil {
				t.Fatal("got no error")
			}
		})
	}
}

func TestSecureRandIsNotRepeatable(t *testing.T) {
	a, b := SecureRand(), SecureRand()
	if a.Uint64() == b.Uint64() && a.Uint64() == b.Uint64() {
		t.Fatal("two generators gave the same numbers")
	}
}
