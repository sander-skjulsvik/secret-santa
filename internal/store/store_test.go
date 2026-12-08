package store

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	s.SetClock(func() time.Time { return time.Unix(1_800_000_000, 0) })
	return s, path
}

func seeded(seed uint64) *rand.Rand { return rand.New(rand.NewPCG(seed, seed)) }

// group makes a draw with the given people and returns its ID and their IDs
// by name.
func group(t *testing.T, s *Store, names ...string) (int64, map[string]int64) {
	t.Helper()
	drawID, err := s.CreateDraw("Test draw", "")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	for _, n := range names {
		id, err := s.AddParticipant(drawID, n)
		if err != nil {
			t.Fatal(err)
		}
		ids[n] = id
	}
	return drawID, ids
}

func TestOpenTwiceKeepsData(t *testing.T) {
	s, path := open(t)
	if _, err := s.CreateDraw("Test draw", "Budget 200"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	draws, err := s2.Draws()
	if err != nil {
		t.Fatal(err)
	}
	if len(draws) != 1 || draws[0].Description != "Budget 200" {
		t.Fatalf("got %+v", draws)
	}
}

func TestInputIsChecked(t *testing.T) {
	s, _ := open(t)
	var inputErr InputError
	for _, title := range []string{"", "   ", string(make([]rune, MaxTitle+1))} {
		if _, err := s.CreateDraw(title, ""); !errors.As(err, &inputErr) {
			t.Errorf("title %q: got %v, want an InputError", title, err)
		}
	}
	drawID, _ := group(t, s, "Alice")
	for _, name := range []string{"", "alice", "Two\nlines"} {
		if _, err := s.AddParticipant(drawID, name); !errors.As(err, &inputErr) {
			t.Errorf("name %q: got %v, want an InputError", name, err)
		}
	}
}

func TestPartnersAreMutualAndMoveCleanly(t *testing.T) {
	s, _ := open(t)
	drawID, id := group(t, s, "Alice", "Bob", "Carol")
	partnerOf := func() map[string]int64 {
		people, err := s.Participants(drawID)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]int64{}
		for _, p := range people {
			m[p.Name] = p.PartnerID
		}
		return m
	}

	if err := s.SetPartner(drawID, id["Alice"], id["Bob"]); err != nil {
		t.Fatal(err)
	}
	if got := partnerOf(); got["Alice"] != id["Bob"] || got["Bob"] != id["Alice"] || got["Carol"] != 0 {
		t.Fatalf("after Alice–Bob: %v", got)
	}

	// Carol takes Bob: Alice is left without a partner.
	if err := s.SetPartner(drawID, id["Carol"], id["Bob"]); err != nil {
		t.Fatal(err)
	}
	if got := partnerOf(); got["Alice"] != 0 || got["Bob"] != id["Carol"] || got["Carol"] != id["Bob"] {
		t.Fatalf("after Carol–Bob: %v", got)
	}

	if err := s.SetPartner(drawID, id["Bob"], 0); err != nil {
		t.Fatal(err)
	}
	if got := partnerOf(); got["Bob"] != 0 || got["Carol"] != 0 {
		t.Fatalf("after removing Bob's partner: %v", got)
	}

	if err := s.SetPartner(drawID, id["Alice"], id["Alice"]); err == nil {
		t.Fatal("someone became their own partner")
	}
	other, otherIDs := group(t, s, "Dave")
	if err := s.SetPartner(drawID, id["Alice"], otherIDs["Dave"]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("partner from another draw (%d): got %v, want ErrNotFound", other, err)
	}
}

func TestRemovingSomeoneLeavesTheirPartnerSingle(t *testing.T) {
	s, _ := open(t)
	drawID, id := group(t, s, "Alice", "Bob", "Carol")
	if err := s.SetPartner(drawID, id["Alice"], id["Bob"]); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveParticipant(drawID, id["Bob"]); err != nil {
		t.Fatal(err)
	}
	people, _ := s.Participants(drawID)
	for _, p := range people {
		if p.PartnerID != 0 {
			t.Fatalf("%s still has partner %d", p.Name, p.PartnerID)
		}
	}
}

func TestDrawLocksTheGroupUntilUndone(t *testing.T) {
	s, _ := open(t)
	drawID, id := group(t, s, "Alice", "Bob", "Carol", "Dave")
	if err := s.RunDraw(drawID, seeded(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddParticipant(drawID, "Erin"); !errors.Is(err, ErrDrawn) {
		t.Errorf("add after draw: got %v", err)
	}
	if err := s.RemoveParticipant(drawID, id["Alice"]); !errors.Is(err, ErrDrawn) {
		t.Errorf("remove after draw: got %v", err)
	}
	if err := s.SetPartner(drawID, id["Alice"], id["Bob"]); !errors.Is(err, ErrDrawn) {
		t.Errorf("partner after draw: got %v", err)
	}
	if err := s.RunDraw(drawID, seeded(2)); !errors.Is(err, ErrDrawn) {
		t.Errorf("second draw: got %v", err)
	}
	// The title and description can still change.
	if err := s.UpdateDraw(drawID, "New title", "New description"); err != nil {
		t.Errorf("update after draw: %v", err)
	}

	if _, err := s.Reveal(id["Alice"]); err != nil {
		t.Fatal(err)
	}
	if err := s.UndoDraw(drawID); err != nil {
		t.Fatal(err)
	}
	people, _ := s.Participants(drawID)
	for _, p := range people {
		if p.Seen() {
			t.Errorf("%s is still marked as seen after undo", p.Name)
		}
	}
	if _, err := s.Reveal(id["Alice"]); !errors.Is(err, ErrNotDrawn) {
		t.Errorf("reveal after undo: got %v", err)
	}
	if _, err := s.AddParticipant(drawID, "Erin"); err != nil {
		t.Errorf("add after undo: %v", err)
	}
	if err := s.UndoDraw(drawID); !errors.Is(err, ErrNotDrawn) {
		t.Errorf("undo twice: got %v", err)
	}
}

func TestImpossibleDrawSavesNothing(t *testing.T) {
	s, _ := open(t)
	drawID, id := group(t, s, "Alice", "Bob", "Carol")
	if err := s.SetPartner(drawID, id["Alice"], id["Bob"]); err != nil {
		t.Fatal(err)
	}
	var inputErr InputError
	if err := s.RunDraw(drawID, seeded(1)); !errors.As(err, &inputErr) {
		t.Fatalf("got %v, want an InputError", err)
	}
	d, _ := s.Draw(drawID)
	if d.Drawn() {
		t.Fatal("the draw is marked as made")
	}
}

func TestRevealFollowsTheLoopAndMarksSeen(t *testing.T) {
	s, _ := open(t)
	names := []string{"Alice", "Bob", "Carol", "Dave", "Erin"}
	drawID, id := group(t, s, names...)
	if err := s.SetPartner(drawID, id["Alice"], id["Bob"]); err != nil {
		t.Fatal(err)
	}
	if err := s.RunDraw(drawID, seeded(7)); err != nil {
		t.Fatal(err)
	}
	// Walking the loop from Alice must visit everyone once.
	visited := map[string]bool{}
	at := "Alice"
	for range names {
		next, err := s.Reveal(id[at])
		if err != nil {
			t.Fatal(err)
		}
		if next == at || visited[next] {
			t.Fatalf("%s gives to %s, which breaks the loop", at, next)
		}
		if (at == "Alice" && next == "Bob") || (at == "Bob" && next == "Alice") {
			t.Fatalf("%s drew their partner", at)
		}
		visited[next] = true
		at = next
	}
	if at != "Alice" || len(visited) != len(names) {
		t.Fatalf("the loop ended at %s after visiting %d", at, len(visited))
	}
	people, _ := s.Participants(drawID)
	for _, p := range people {
		if !p.Seen() {
			t.Errorf("%s isn't marked as seen", p.Name)
		}
	}
}

func TestLinks(t *testing.T) {
	s, path := open(t)
	drawID, id := group(t, s, "Alice", "Bob", "Carol")

	links, err := s.MakeMissingLinks(drawID)
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 3 {
		t.Fatalf("got %d links, want 3", len(links))
	}
	again, err := s.MakeMissingLinks(drawID)
	if err != nil || len(again) != 0 {
		t.Fatalf("second run made %d links (%v), want none", len(again), err)
	}

	byName := map[string]string{}
	for _, l := range links {
		if !TokenLooksValid(l.Token) {
			t.Fatalf("token %q doesn't look valid", l.Token)
		}
		byName[l.Name] = l.Token
		p, d, err := s.ByToken(l.Token)
		if err != nil {
			t.Fatal(err)
		}
		if p.Name != l.Name || d.ID != drawID {
			t.Fatalf("token for %s found %s in draw %d", l.Name, p.Name, d.ID)
		}
	}

	replaced, err := s.ReplaceLink(drawID, id["Alice"])
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ByToken(byName["Alice"]); !errors.Is(err, ErrNotFound) {
		t.Errorf("old link still works: %v", err)
	}
	if p, _, err := s.ByToken(replaced.Token); err != nil || p.Name != "Alice" {
		t.Errorf("new link: %v, %v", p.Name, err)
	}
	if _, err := s.ReplaceLink(drawID+1, id["Alice"]); !errors.Is(err, ErrNotFound) {
		t.Errorf("replace through another draw: got %v", err)
	}
	for _, bad := range []string{"", "short", "not a token at all!!!!", byName["Bob"] + "x"} {
		if _, _, err := s.ByToken(bad); !errors.Is(err, ErrNotFound) {
			t.Errorf("token %q: got %v", bad, err)
		}
	}

	// The database must hold no working link, only hashes.
	s.Close()
	for _, suffix := range []string{"", "-wal"} {
		raw, err := os.ReadFile(path + suffix)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, tok := range append([]string{replaced.Token}, byName["Bob"], byName["Carol"]) {
			if bytes.Contains(raw, []byte(tok)) {
				t.Fatalf("the database file%s contains a token", suffix)
			}
		}
	}
}

func TestDeleteDrawRemovesEverything(t *testing.T) {
	s, _ := open(t)
	drawID, _ := group(t, s, "Alice", "Bob", "Carol")
	links, _ := s.MakeMissingLinks(drawID)
	if err := s.RunDraw(drawID, seeded(1)); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteDraw(drawID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ByToken(links[0].Token); !errors.Is(err, ErrNotFound) {
		t.Errorf("link still works: %v", err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM participants) + (SELECT COUNT(*) FROM picks)`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d rows left behind", n)
	}
	if err := s.DeleteDraw(drawID); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete twice: got %v", err)
	}
}
