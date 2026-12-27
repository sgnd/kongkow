package vault

import (
	"errors"
	"testing"
	"time"
)

// A Threads token keeps when it expires; a refresh replaces the value and
// the expiry in one write, keeps the kind, provider and host, and leaves
// nothing of the old value.
func TestRefreshReplacesTheValue(t *testing.T) {
	freshHome(t)
	exp := time.Date(2027, 2, 24, 0, 0, 0, 0, time.UTC)
	if err := SetExpiring("th", "OLD-LONG-TOKEN", Token, "", "threads", "graph.threads.net", exp); err != nil {
		t.Fatal(err)
	}
	c, err := ResolveFor("credential:th", "threads", "graph.threads.net")
	if err != nil || c.Value != "OLD-LONG-TOKEN" || !c.ExpiresAt.Equal(exp) || c.UpdatedAt.IsZero() {
		t.Fatalf("resolve %+v %v", c, err)
	}
	later := exp.AddDate(0, 2, 0)
	if err := Refresh("th", "threads", "graph.threads.net", "NEW-LONG-TOKEN", c.UpdatedAt, later); err != nil {
		t.Fatal(err)
	}
	if v, err := get("th"); err != nil || v != "NEW-LONG-TOKEN" {
		t.Fatalf("after refresh %q %v", v, err)
	}
	i, err := Get("th")
	if err != nil || !i.ExpiresAt.Equal(later) || i.Kind != Token || i.Provider != "threads" || i.Host != "graph.threads.net" {
		t.Fatalf("info %+v %v", i, err)
	}
	f, err := load()
	if err != nil || len(f.Entries) != 1 {
		t.Fatalf("entries %v %v", f, err)
	}
	if err := Refresh("th", "threads", "other.example", "X-TOKEN-VALUE", i.UpdatedAt, later); err == nil {
		t.Fatal("a refresh for another host was written")
	}
	if err := Refresh("gone", "threads", "graph.threads.net", "X-TOKEN-VALUE", i.UpdatedAt, later); err == nil {
		t.Fatal("a refresh of a missing credential was written")
	}
}

// A token a person replaced while a refresh was on its way is kept: the
// refresh of the value read before is refused with ErrChanged.
func TestRefreshKeepsAValueWrittenSince(t *testing.T) {
	freshHome(t)
	exp := time.Date(2027, 2, 24, 0, 0, 0, 0, time.UTC)
	if err := SetExpiring("th", "OLD-LONG-TOKEN", Token, "", "threads", "graph.threads.net", exp); err != nil {
		t.Fatal(err)
	}
	read, err := ResolveFor("credential:th", "threads", "graph.threads.net")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond) // UpdatedAt must differ from the read one
	if err := SetExpiring("th", "PERSON-NEW-TOKEN", Token, "", "threads", "graph.threads.net", exp); err != nil {
		t.Fatal(err)
	}
	err = Refresh("th", "threads", "graph.threads.net", "REFRESH-OF-OLD", read.UpdatedAt, exp.AddDate(0, 2, 0))
	if !errors.Is(err, ErrChanged) {
		t.Fatalf("want ErrChanged, got %v", err)
	}
	if v, err := get("th"); err != nil || v != "PERSON-NEW-TOKEN" {
		t.Fatalf("value %q %v", v, err)
	}
}
