package cli

import (
	"time"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/store"
)

// storeCalls keeps the count of LinkedIn calls per credential and UTC day
// in the store (docs/design/linkedin-member-channel.md, "Limits"). Each
// call is counted in its own store transaction, before it is made.
type storeCalls struct{}

func (storeCalls) Used(credential, day string) (int, error) {
	st, err := store.Load()
	if err != nil {
		return 0, err
	}
	return callsOn(st, credential, day), nil
}

func (storeCalls) Take(credential, day string, limit int) error {
	return store.Update(func(s *store.State) error {
		c := s.Calls[credential]
		if c == nil {
			c = &store.Calls{Credential: credential}
			s.Calls[credential] = c
		}
		if c.Day != day {
			c.Day, c.Calls = day, 0
		}
		if c.Calls >= limit {
			return dest.ErrCallBudget
		}
		c.Calls++
		return nil
	})
}

// callsOn is how many calls credential made on day, as the store counts
// them; a record of another day counts zero.
func callsOn(s *store.State, credential, day string) int {
	if c := s.Calls[credential]; c != nil && c.Day == day {
		return c.Calls
	}
	return 0
}

// linkedinItemCost is what post p costs on LinkedIn channel c: 1 call, 2
// per image of the set c gets (its own set, or the post's), 1 more when c
// has no member yet.
func linkedinItemCost(p *store.Post, c *store.Channel) int {
	media, _, _ := mediaFor(p, c)
	return dest.LinkedInCost(len(media), c.Member == "")
}

// checkCallBudget refuses one more LinkedIn send of post p to channel c at
// time at that would pass the day's calls of c's credential: the calls
// made today (when at is today in UTC), the pending items due on that UTC
// day on every channel with the same credential, extra (sends of this run
// counted before this one) and this post. Other providers pass.
func checkCallBudget(s *store.State, p *store.Post, c *store.Channel, at, now time.Time, extra int) error {
	if c.Provider != store.LinkedIn {
		return nil
	}
	day := dest.LinkedInDay(at)
	used := 0
	if day == dest.LinkedInDay(now) {
		used = callsOn(s, c.Credential, day)
	}
	pending := extra
	for _, it := range s.Items {
		if it.Status != store.Pending || dest.LinkedInDay(it.At) != day {
			continue
		}
		ic, ip := s.Channels[it.Channel], s.Posts[it.Post]
		if ic == nil || ip == nil || ic.Provider != store.LinkedIn || ic.Credential != c.Credential {
			continue
		}
		pending += linkedinItemCost(ip, ic)
	}
	cost := linkedinItemCost(p, c)
	if used+pending+cost > dest.LinkedInDayCalls {
		return dest.CallsReached(c.Name, used, pending, cost)
	}
	return nil
}

// checkCallsNow refuses a send now of post p to chs when the LinkedIn
// channels among them, summed per credential, would pass the day's calls,
// before anything is sent.
func checkCallsNow(s *store.State, p *store.Post, chs []*store.Channel, now time.Time) error {
	before := map[string]int{}
	for _, c := range chs {
		if c.Provider != store.LinkedIn {
			continue
		}
		if err := checkCallBudget(s, p, c, now, now, before[c.Credential]); err != nil {
			return err
		}
		before[c.Credential] += linkedinItemCost(p, c)
	}
	return nil
}

// keepMember stores the member ID a send read from LinkedIn on channel
// name, when the channel still has no member and the same credential.
func keepMember(name, credential string, res *dest.Result) {
	if res == nil || res.Member == "" || g.dryRun {
		return
	}
	_ = store.Update(func(s *store.State) error {
		if c := s.Channels[name]; c != nil && c.Member == "" && c.Credential == credential {
			c.Member = res.Member
		}
		return nil
	})
}
