package vault

import (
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
	if err := Refresh("th", "threads", "graph.threads.net", "NEW-LONG-TOKEN", later); err != nil {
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
	if err := Refresh("th", "threads", "other.example", "X-TOKEN-VALUE", later); err == nil {
		t.Fatal("a refresh for another host was written")
	}
	if err := Refresh("gone", "threads", "graph.threads.net", "X-TOKEN-VALUE", later); err == nil {
		t.Fatal("a refresh of a missing credential was written")
	}
}
