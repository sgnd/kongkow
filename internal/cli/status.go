package cli

import (
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// nextShown is how many due items `status` lists.
const nextShown = 5

type schedulerState struct {
	Running   bool      `json:"running"`
	LastRound time.Time `json:"last_round,omitzero"`
}

type statusResult struct {
	Scheduler schedulerState `json:"scheduler"`
	Next      []*store.Item  `json:"next"`
	Failed    []*store.Item  `json:"failed"`
}

func (r statusResult) Text(w *out.Lines) {
	switch {
	case r.Scheduler.Running && !r.Scheduler.LastRound.IsZero():
		w.Linef("scheduler: running, last round %s", out.Time(r.Scheduler.LastRound, "2006-01-02 15:04"))
	case r.Scheduler.Running:
		w.Fixed("scheduler: running\n")
	case !r.Scheduler.LastRound.IsZero():
		w.Linef("scheduler: not running, last round %s; start it with `kongkow schedule start`", out.Time(r.Scheduler.LastRound, "2006-01-02 15:04"))
	default:
		w.Fixed("scheduler: not running; start it with `kongkow schedule start`\n")
	}
	if len(r.Next) == 0 {
		w.Fixed("next: nothing scheduled\n")
	}
	for _, it := range r.Next {
		w.Linef("next: %s", itemLine(it))
	}
	for _, it := range r.Failed {
		w.Linef("failed: %s", itemLine(it))
	}
}

// schedulerRuns says whether a scheduler holds the lock of the data folder.
func schedulerRuns() (bool, error) {
	unlock, free, err := store.TryLock(store.SchedulerLock)
	if err != nil {
		return false, err
	}
	if free {
		unlock()
	}
	return !free, nil
}

// lastRound is the time of the scheduler's last round, zero when none ran.
func lastRound() time.Time {
	b, err := os.ReadFile(store.Path(lastRoundFile))
	if err != nil {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	if err != nil {
		return time.Time{}
	}
	return t
}

func statusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Whether the scheduler runs, the next items and those that failed in the last 7 days; it only shows",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			running, err := schedulerRuns()
			if err != nil {
				return err
			}
			r := statusResult{Scheduler: schedulerState{Running: running, LastRound: lastRound()}, Next: []*store.Item{}, Failed: []*store.Item{}}
			now := time.Now()
			for _, it := range st.SortedItems() {
				switch {
				case it.Status == store.Pending && len(r.Next) < nextShown:
					r.Next = append(r.Next, shown(it))
				case it.Status == store.Failed && now.Sub(it.UpdatedAt) < failedJobsWindow:
					r.Failed = append(r.Failed, shown(it))
				}
			}
			out.P.Print("status", r, nil)
			return nil
		},
	}
}
