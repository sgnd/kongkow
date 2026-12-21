package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

func TestParseSlots(t *testing.T) {
	got, err := parseSlots(" 13:00, 9:05,13:00,")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "09:05" || got[1] != "13:00" {
		t.Fatalf("slots %v", got)
	}
	if _, err := parseSlots("25:00"); err == nil {
		t.Fatal("25:00 should be refused")
	}
	if got, _ := parseSlots(""); len(got) != 0 {
		t.Fatalf("empty: %v", got)
	}
}

func TestNextFreeSlot(t *testing.T) {
	d := &store.Channel{Name: "f1", Slots: []string{"09:00", "18:00"}}
	s := &store.State{Items: map[string]*store.Item{}, Settings: store.DefaultSettings()}
	now := time.Date(2030, 1, 10, 12, 0, 0, 0, time.Local)
	at, err := nextFreeSlot(s, d, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2030, 1, 10, 18, 0, 0, 0, time.Local); !at.Equal(want) {
		t.Fatalf("got %v want %v", at, want)
	}
	// Taken by a pending item: the next one is tomorrow 09:00.
	s.Items["j"] = &store.Item{Channel: "f1", At: at.UTC(), Status: store.Pending}
	at, _ = nextFreeSlot(s, d, now)
	if want := time.Date(2030, 1, 11, 9, 0, 0, 0, time.Local); !at.Equal(want) {
		t.Fatalf("got %v want %v", at, want)
	}
	// A done item frees nothing new, a cancelled one gives its slot back.
	s.Items["j"].Status = store.Cancelled
	at, _ = nextFreeSlot(s, d, now)
	if want := time.Date(2030, 1, 10, 18, 0, 0, 0, time.Local); !at.Equal(want) {
		t.Fatalf("got %v want %v", at, want)
	}
	// Every slot inside the horizon taken: QUEUE_FULL.
	s.Settings.HorizonDays = 1
	s.Items["a"] = &store.Item{Channel: "f1", At: time.Date(2030, 1, 10, 18, 0, 0, 0, time.Local).UTC(), Status: store.Pending}
	s.Items["b"] = &store.Item{Channel: "f1", At: time.Date(2030, 1, 11, 9, 0, 0, 0, time.Local).UTC(), Status: store.Pending}
	s.Items["c"] = &store.Item{Channel: "f1", At: time.Date(2030, 1, 11, 18, 0, 0, 0, time.Local).UTC(), Status: store.Running}
	if _, err := nextFreeSlot(s, d, now); err == nil || !strings.Contains(err.Error(), "QUEUE_FULL") {
		t.Fatalf("want QUEUE_FULL, got %v", err)
	}
}

func TestNextSlotCommand(t *testing.T) {
	setupJobs(t)
	run(t, out.ExitUsage, "post", "publish", "n1", "--to", "f1", "--next-slot") // no slots yet
	run(t, 0, "channel", "file", "edit", "f1", "--slots", "09:00,18:00")
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--next-slot")
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--next-slot")
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[time.Time]bool{}
	for _, j := range st.Items {
		if seen[j.At] {
			t.Fatalf("two items share slot %v", j.At)
		}
		seen[j.At] = true
	}
	if len(seen) != 2 {
		t.Fatalf("want 2 items, got %d", len(seen))
	}
	run(t, out.ExitUsage, "channel", "file", "edit", "f1", "--slots", "nine")
	run(t, 0, "channel", "file", "edit", "f1", "--slots", "")
	run(t, out.ExitUsage, "post", "publish", "n1", "--to", "f1", "--next-slot")
}
