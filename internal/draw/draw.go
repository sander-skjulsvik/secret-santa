// Package draw makes Secret Santa draws.
package draw

import (
	crand "crypto/rand"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
)

// MinParticipants is the smallest group a loop can be made for.
const MinParticipants = 3

// maxAttempts bounds the search. Whenever a loop exists, a random order is
// valid with a probability of about one in three or better, so running out
// means something is wrong, not bad luck.
const maxAttempts = 100_000

var (
	// ErrTooFew means there are fewer than MinParticipants people.
	ErrTooFew = fmt.Errorf("a draw needs at least %d people", MinParticipants)
	// ErrImpossible means no loop can keep every couple apart.
	ErrImpossible = errors.New("with three people, a loop always puts everyone next to everyone else, so nobody can be in a couple")
	// ErrNotFound means the search gave up. It shouldn't happen.
	ErrNotFound = errors.New("couldn't find a loop that keeps every couple apart")
)

// Loop puts everyone in one random loop and returns who gives to whom: each
// person gives to the next one in the loop, and the last gives to the first.
//
// Nobody draws themselves, and partners are never next to each other, so they
// don't draw each other in either direction. Because it's one loop, no two
// people draw each other either. Every valid loop is equally likely.
//
// partners maps a person to their partner, and must list both directions.
func Loop(ids []int64, partners map[int64]int64, r *rand.Rand) (map[int64]int64, error) {
	if len(ids) < MinParticipants {
		return nil, ErrTooFew
	}
	order := slices.Clone(ids)
	slices.Sort(order)
	for i := 1; i < len(order); i++ {
		if order[i] == order[i-1] {
			return nil, fmt.Errorf("person %d is listed twice", order[i])
		}
	}
	for a, b := range partners {
		if a == b {
			return nil, fmt.Errorf("person %d is their own partner", a)
		}
		if !slices.Contains(order, a) || !slices.Contains(order, b) {
			return nil, fmt.Errorf("couple %d and %d isn't part of this draw", a, b)
		}
		if partners[b] != a {
			return nil, fmt.Errorf("person %d has %d as partner, but not the other way round", a, b)
		}
	}
	if len(order) == 3 && len(partners) > 0 {
		return nil, ErrImpossible
	}

	// The first person stays put and the rest are shuffled. Turning a loop
	// round doesn't change who gives to whom, so this picks every loop with
	// the same probability.
	rest := order[1:]
	for range maxAttempts {
		r.Shuffle(len(rest), func(i, j int) { rest[i], rest[j] = rest[j], rest[i] })
		if keepsCouplesApart(order, partners) {
			picks := make(map[int64]int64, len(order))
			for i, giver := range order {
				picks[giver] = order[(i+1)%len(order)]
			}
			return picks, nil
		}
	}
	return nil, ErrNotFound
}

func keepsCouplesApart(order []int64, partners map[int64]int64) bool {
	for i, a := range order {
		b := order[(i+1)%len(order)]
		if p, ok := partners[a]; ok && p == b {
			return false
		}
	}
	return true
}

// SecureRand returns a generator seeded from the operating system's secure
// random source, so a draw can't be predicted or repeated.
func SecureRand() *rand.Rand {
	var seed [32]byte
	crand.Read(seed[:]) // never returns an error since Go 1.24
	return rand.New(rand.NewChaCha8(seed))
}
