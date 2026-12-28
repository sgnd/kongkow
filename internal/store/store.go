// Package store keeps kongkow state (posts, channels, groups, bookmarks,
// scheduled items, settings) in the sealed store under $KONGKOW_HOME
// (default ~/.kongkow).
package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/sgnd/kongkow/internal/flock"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/tmpclean"
)

const (
	KindPost     = "post"
	KindChannel  = "channel"
	KindGroup    = "group"
	KindBookmark = "bookmark"
	KindSchedule = "schedule"
	KindSource   = "source"
	KindCalls    = "calls"
)

// Post is local content waiting to be published. The groups it belongs to
// are kept on the groups.
type Post struct {
	Name  string   `json:"name"`
	Title string   `json:"title,omitempty"`
	Body  string   `json:"body,omitempty"`
	Media []string `json:"media,omitempty"` // local file paths
	Alt   []string `json:"alt,omitempty"`   // alt text per media file, same order
	Tags  []string `json:"tags,omitempty"`
	Notes string   `json:"notes,omitempty"`
	// Variants is the text sent to a channel instead of Body, by channel
	// name.
	Variants map[string]string `json:"variants,omitempty"`
	// MediaVariants are the images and alt texts sent to a channel
	// instead of Media and Alt, by channel name. A present key with no
	// images is a channel that gets none.
	MediaVariants map[string]MediaSet `json:"media_variants,omitempty"`
	CreatedAt     time.Time           `json:"created_at"`
	UpdatedAt     time.Time           `json:"updated_at"`
	Rec           Rec                 `json:"-"`
}

// MediaSet is the images of one channel of a post, with their alt texts
// in the same order.
type MediaSet struct {
	Media []string `json:"media,omitempty"` // local file paths
	Alt   []string `json:"alt,omitempty"`
}

// Channel is one place posts go: an account on a network, or a folder.
// Exactly one of Chat, Server, Dir, MediaBase and Visibility is the
// provider's own field; a Facebook channel has none, and keeps its Page.
type Channel struct {
	Name       string   `json:"name"`
	Provider   string   `json:"provider"`             // telegram | mastodon | bluesky | threads | linkedin | facebook | instagram | file
	Chat       string   `json:"chat,omitempty"`       // telegram: the chat ID
	Server     string   `json:"server,omitempty"`     // mastodon: the instance; bluesky: the service, empty is bsky.social
	Dir        string   `json:"dir,omitempty"`        // file: the folder
	MediaBase  string   `json:"media_base,omitempty"` // threads, instagram: the public https folder its images are fetched from
	Visibility string   `json:"visibility,omitempty"` // linkedin: public or connections; empty is public
	Member     string   `json:"member,omitempty"`     // linkedin: the member ID (userinfo sub) of its token
	Page       *Page    `json:"page,omitempty"`       // facebook: the Page its token posts as
	Account    *Account `json:"account,omitempty"`    // instagram: the account its token posts as
	Credential string   `json:"credential,omitempty"` // credential:NAME
	Protected  bool     `json:"protected"`
	Slots      []string `json:"slots,omitempty"` // daily post times, HH:MM local, sorted
	Tags       []string `json:"tags,omitempty"`
	Notes      string   `json:"notes,omitempty"`
	Signature  string   `json:"signature,omitempty"` // added to the end of every post published here
	// ReplySends are the replies to comments sent through the channel
	// whose answer is not clear yet, each with its handle saved before the
	// send (docs/design/comments.md, "Store change"). They go with the
	// channel when it is renamed or removed.
	ReplySends []ReplySend `json:"reply_sends,omitempty"`
	CreatedAt  time.Time   `json:"created_at"`
	UpdatedAt  time.Time   `json:"updated_at"`
	Rec        Rec         `json:"-"`
}

const (
	Telegram  = "telegram"
	Mastodon  = "mastodon"
	Bluesky   = "bluesky"
	Threads   = "threads"
	LinkedIn  = "linkedin"
	Facebook  = "facebook"
	Instagram = "instagram"
	File      = "file"
)

// Providers are the providers of a channel, in the order help lists them.
var Providers = []string{Telegram, Mastodon, Bluesky, Threads, LinkedIn, Facebook, Instagram, File}

// Page is the Facebook Page a channel posts as: its ID and its name, as
// Meta's /me answered for the channel's token.
type Page struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Account is the Instagram professional account a channel posts as: its
// IG ID and user name, as Meta's /me answered for the channel's token.
type Account struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

// Group holds posts and channels by name.
type Group struct {
	Name      string    `json:"name"`
	Title     string    `json:"title,omitempty"`
	Posts     []string  `json:"posts,omitempty"`
	Channels  []string  `json:"channels,omitempty"`
	Tags      []string  `json:"tags,omitempty"`
	Notes     string    `json:"notes,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Rec       Rec       `json:"-"`
}

// Bookmark is a saved URL or reference.
type Bookmark struct {
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	Title     string    `json:"title,omitempty"`
	Notes     string    `json:"notes,omitempty"`
	Tags      []string  `json:"tags,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Rec       Rec       `json:"-"`
}

// Item is a scheduled item: one post going to one channel at one time.
type Item struct {
	ID      string    `json:"id"`
	Post    string    `json:"post"`
	Channel string    `json:"channel"`
	At      time.Time `json:"at"`
	Status  string    `json:"status"`  // pending | running | waiting | done | failed | cancelled
	HeldBy  string    `json:"held_by"` // local: this computer sends it
	Result  string    `json:"result,omitempty"`
	URL     string    `json:"url,omitempty"` // the live post, when the channel has a public page
	// NoSignature sends the post without the channel's signature
	// (post publish --no-signature).
	NoSignature bool `json:"no_signature,omitempty"`
	// NoCard sends a Bluesky post without a link card (post publish
	// --no-card).
	NoCard bool `json:"no_card,omitempty"`
	// Approved is the digest of the post a person said yes to sending to a
	// protected channel; empty for any other item.
	Approved string `json:"approved,omitempty"`
	// Thread sends the post as a reply chain when it is longer than one
	// part (post publish --thread), NoCounter leaves out the " 1/4", and
	// Break is the line that ends a part ("" splits by the limit).
	Thread    bool   `json:"thread,omitempty"`
	NoCounter bool   `json:"no_counter,omitempty"`
	Break     string `json:"break,omitempty"`
	// Parts are the sends of the item, in order: one part for a single
	// post, and the parts of a chain once it started. PartsDigest is the
	// digest of a chain's texts and images: a resume refuses a post that
	// changed since.
	Parts       []Part    `json:"parts,omitempty"`
	PartsDigest string    `json:"parts_digest,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	Rec         Rec       `json:"-"`
}

// Part is one send of an item: a single post, or one part of a thread
// chain (docs/design/thread-chains.md). Its handle (RKey, Key, Path or
// Ref) is saved before it is sent, so a send whose answer was lost can be
// checked later (docs/design/idempotent-publish.md).
type Part struct {
	N      int    `json:"n"`
	Status string `json:"status"` // not_sent | sending | sent | waiting | failed | unknown
	// RemoteID is the network's ID of the part: a Bluesky at:// URI, a
	// Mastodon status ID, a Threads media ID. CID is the Bluesky record's.
	RemoteID string `json:"remote_id,omitempty"`
	CID      string `json:"cid,omitempty"`
	// RKey is the Bluesky record key Kongkow set, Key the Mastodon
	// Idempotency-Key, Path the file a folder channel writes, and Ref the
	// Threads or Instagram container of the part.
	RKey string `json:"rkey,omitempty"`
	Key  string `json:"key,omitempty"`
	Path string `json:"path,omitempty"`
	Ref  string `json:"ref,omitempty"`
	URL  string `json:"url,omitempty"`
	// SentDigest is the digest of the text and images sent: a check after
	// a lost answer runs only while the post still has it.
	SentDigest string `json:"sent_digest,omitempty"`
	Error      string `json:"error,omitempty"`
	// TriedAt is when the part was last sent, FirstTriedAt when it was
	// first sent, and HandleAt when its handle was first used: the first
	// send with a key or record key, or the moment a container was made.
	TriedAt      time.Time `json:"tried_at,omitzero"`
	FirstTriedAt time.Time `json:"first_tried_at,omitzero"`
	HandleAt     time.Time `json:"handle_at,omitzero"`
	// CheckedAt is when Kongkow last checked a send whose answer was
	// lost, and Check what it found: found, absent_by_handle,
	// absent_by_lookup or unclear; superseded when a person sent a
	// changed post in its place.
	CheckedAt time.Time `json:"checked_at,omitzero"`
	Check     string    `json:"check,omitempty"`
	// WaitUntil is when a part the network asked to slow down may go
	// again, and Waits how many slow-downs in a row it met
	// (docs/design/retry-waiting.md). Any other outcome clears both.
	WaitUntil time.Time `json:"wait_until,omitzero"`
	Waits     int       `json:"waits,omitempty"`
}

// ReplySend is one attempt of a reply to a comment: the comment it
// answers, the digest of its text (dest.ReplyDigest), and its send. It is
// dropped once its answer is clear; a lost one is kept until a rerun
// makes its answer clear, or the channel is removed.
type ReplySend struct {
	Target string `json:"target"`
	Digest string `json:"digest"`
	Part   Part   `json:"part"`
}

// The states of a part.
const (
	PartNotSent = "not_sent"
	PartSending = "sending"
	PartSent    = "sent"
	// PartWaiting: the network refused it with a clear "slow down"; it
	// goes again after WaitUntil.
	PartWaiting = "waiting"
	PartFailed  = "failed"
	PartUnknown = "unknown"
)

const (
	Pending = "pending"
	Running = "running"
	// Waiting: a part of the item waits after a slow-down; the scheduler
	// or `schedule retry` sends it after its time.
	Waiting   = "waiting"
	Done      = "done"
	Failed    = "failed"
	Cancelled = "cancelled"

	HeldLocal = "local"
)

// Source is a web feed (RSS 2.0 or Atom) whose new items become posts
// (docs/design/posts-from-feed.md).
type Source struct {
	Name string   `json:"name"`
	URL  string   `json:"url"`
	To   []string `json:"to"` // channel names
	// NoPublish keeps the posts it makes unsent: nothing is scheduled.
	NoPublish bool `json:"no_publish,omitempty"`
	// Every is how often the scheduler reads the feed, in minutes.
	Every int `json:"every_minutes"`
	// Seen holds a digest of the key of each item already taken, newest
	// last, at most SourceSeenMax.
	Seen []string `json:"seen,omitempty"`
	// Seeded: the first read is done. It takes the items there are and
	// posts none.
	Seeded       bool      `json:"seeded"`
	ETag         string    `json:"etag,omitempty"`
	LastModified string    `json:"last_modified,omitempty"`
	LastCheck    time.Time `json:"last_check,omitzero"`
	LastError    string    `json:"last_error,omitempty"`
	Posted       int       `json:"posted"`
	// More: the last read found more items than one read takes.
	More      bool      `json:"more,omitempty"`
	Notes     string    `json:"notes,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Rec       Rec       `json:"-"`
}

// Calls is the count of the calls Kongkow made with one credential in one
// UTC day, for a network with a daily call limit per member (LinkedIn,
// docs/design/linkedin-member-channel.md, "Limits"). Day is YYYY-MM-DD in
// UTC; a record of an earlier day counts as zero.
type Calls struct {
	Credential string `json:"credential"` // credential:NAME
	Day        string `json:"day"`
	Calls      int    `json:"calls"`
	Rec        Rec    `json:"-"`
}

// SourceSeenMax is how many item keys a source keeps: ten full reads.
const SourceSeenMax = 500

// Settings are kongkow's own settings (`kongkow config`).
type Settings struct {
	Audit       bool   `json:"audit"`
	HorizonDays int    `json:"schedule_horizon_days"`
	Output      string `json:"output,omitempty"`
}

func DefaultSettings() Settings {
	return Settings{Audit: true, HorizonDays: 30}
}

type State struct {
	Posts     map[string]*Post
	Channels  map[string]*Channel
	Groups    map[string]*Group
	Bookmarks map[string]*Bookmark
	Items     map[string]*Item
	Sources   map[string]*Source
	Calls     map[string]*Calls // by credential
	Settings  Settings

	settingsRec Rec
}

func Home() string {
	if h := os.Getenv("KONGKOW_HOME"); h != "" {
		return h
	}
	d, err := os.UserHomeDir()
	if err != nil {
		return ".kongkow"
	}
	return filepath.Join(d, ".kongkow")
}

func Path(parts ...string) string { return filepath.Join(append([]string{Home()}, parts...)...) }

func EnsureHome() error { return ensureHome() }

func ensureHome() error {
	h := Home()
	made := missingFolders(h)
	if err := os.MkdirAll(h, 0o700); err != nil {
		return err
	}
	for _, d := range made {
		if err := makePrivate(d); err != nil {
			for i := len(made) - 1; i >= 0; i-- {
				_ = os.Remove(made[i])
			}
			return out.Errorf("could not make %s private to you (%w); set KONGKOW_HOME to a folder on an NTFS drive", d, err)
		}
	}
	if len(made) == 0 {
		tightenHome(h)
	}
	return nil
}

var makePrivate = privateHome

func missingFolders(h string) []string {
	var made []string
	for d := h; ; {
		if _, err := os.Stat(d); !errors.Is(err, fs.ErrNotExist) {
			break
		}
		made = append([]string{d}, made...)
		up := filepath.Dir(d)
		if up == d {
			break
		}
		d = up
	}
	return made
}

func (s *State) init() {
	if s.Posts == nil {
		s.Posts = map[string]*Post{}
	}
	if s.Channels == nil {
		s.Channels = map[string]*Channel{}
	}
	if s.Groups == nil {
		s.Groups = map[string]*Group{}
	}
	if s.Bookmarks == nil {
		s.Bookmarks = map[string]*Bookmark{}
	}
	if s.Items == nil {
		s.Items = map[string]*Item{}
	}
	if s.Sources == nil {
		s.Sources = map[string]*Source{}
	}
	if s.Calls == nil {
		s.Calls = map[string]*Calls{}
	}
}

var DryRun bool
var ErrDryRun = errors.New("this command cannot preview its change; nothing was changed")

func Update(fn func(s *State) error) error {
	if DryRun {
		s, err := Load()
		if err != nil {
			return err
		}
		return fn(s)
	}
	return updateStore(fn)
}

func Lock(name string) (unlock func(), err error) {
	if err := ensureHome(); err != nil {
		return nil, err
	}
	lf, err := os.OpenFile(Path(name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := flock.Lock(lf); err != nil {
		lf.Close()
		return nil, err
	}
	return func() { _ = flock.Unlock(lf); lf.Close() }, nil
}

// SchedulerLock is the lock file a running scheduler holds, so one data
// folder has one scheduler. A start takes it without waiting and is refused
// when it is held, so a check must never take it, not even for a moment:
// checks use SchedulerRuns.
const SchedulerLock = ".scheduler.lock"

// schedulerLive is the lock file a running scheduler holds as well, for
// checks: SchedulerRuns takes a shared lock on it for the try alone, which
// only a scheduler excludes. A start waits for it, at most liveWait, so a
// check delays a start and never refuses it.
const schedulerLive = ".scheduler.live"

// liveWait is how long a start that owns SchedulerLock waits for the live
// file. One check holds it for a few microseconds, so a longer wait means
// checks overlap without a gap (the system lets new shared locks in while
// an exclusive one waits). Then the start goes on as the scheduler, since
// SchedulerLock makes it one, and takes the live file when the checks let
// go; until then a check reads it as not running. A quarter second is far
// above one check, even on a loaded machine, and well inside the time a
// service manager or a person waits for a start.
const liveWait = 250 * time.Millisecond

// HoldScheduler makes this process the scheduler of the data folder; ok is
// false when another scheduler holds it.
func HoldScheduler() (release func(), ok bool, err error) {
	unlock, ok, err := TryLock(SchedulerLock)
	if err != nil || !ok {
		return nil, false, err
	}
	lf, err := os.OpenFile(Path(schedulerLive), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		unlock()
		return nil, false, err
	}
	live := &liveLock{f: lf}
	taken := make(chan struct{})
	go func() { live.take(); close(taken) }()
	wait := time.NewTimer(liveWait)
	defer wait.Stop()
	select {
	case <-taken:
	case <-wait.C:
	}
	if err := live.goOn(); err != nil {
		unlock()
		return nil, false, err
	}
	return func() { unlock(); live.release() }, true, nil
}

// liveLock is the scheduler's hold on the live file. take may end after
// the start went on without it: then a failure is a NOTICE, and a take
// that ends after release lets go at once.
type liveLock struct {
	mu                   sync.Mutex
	f                    *os.File
	err                  error
	held, late, released bool
}

func (l *liveLock) take() {
	err := flock.Lock(l.f)
	l.mu.Lock()
	defer l.mu.Unlock()
	if err != nil || l.released {
		if err == nil {
			_ = flock.Unlock(l.f)
		}
		l.f.Close()
		l.err = err
		if err != nil && l.late && !l.released {
			out.Notef(os.Stderr, "NOTICE: the scheduler runs, but could not take %s (%v): `kongkow status` reads it as not running and `kongkow schedule stop` cannot reach it; stop it with Ctrl-C or its service manager.", schedulerLive, err)
		}
		return
	}
	l.held = true
}

// goOn ends the start's wait: the take's error when it failed in time,
// else nil, and a take still waiting goes on alone.
func (l *liveLock) goOn() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return l.err
	}
	l.late = !l.held
	return nil
}

func (l *liveLock) release() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.released = true
	if l.held {
		_ = flock.Unlock(l.f)
		l.f.Close()
	}
}

// SchedulerRuns says whether a scheduler holds the data folder. It takes
// nothing a start takes without waiting, so it never makes a start fail. A
// killed scheduler holds nothing: the system drops the locks of a process
// that ends.
func SchedulerRuns() (bool, error) {
	unlock, free, err := tryLock(schedulerLive, flock.TryLockShared)
	if err != nil {
		return false, err
	}
	if free {
		unlock()
	}
	return !free, nil
}

// TryLock takes the lock file name only when no other process holds it;
// ok is false when one does.
func TryLock(name string) (unlock func(), ok bool, err error) {
	return tryLock(name, flock.TryLock)
}

func tryLock(name string, take func(*os.File) (bool, error)) (unlock func(), ok bool, err error) {
	if err := ensureHome(); err != nil {
		return nil, false, err
	}
	lf, err := os.OpenFile(Path(name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	ok, err = take(lf)
	if err != nil || !ok {
		lf.Close()
		return nil, false, err
	}
	return func() { _ = flock.Unlock(lf); lf.Close() }, true, nil
}

func WriteFileAtomic(path string, b []byte, mode os.FileMode) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer tmpclean.Add(tmp.Name())()
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil
	}
	defer d.Close()
	_ = d.Sync()
	return nil
}

// sortedBy is the values of m in the order of their names.
func sortedBy[T any](m map[string]*T, name func(*T) string) []*T {
	vs := make([]*T, 0, len(m))
	for _, v := range m {
		vs = append(vs, v)
	}
	sort.Slice(vs, func(i, j int) bool { return name(vs[i]) < name(vs[j]) })
	return vs
}

func (s *State) SortedPosts() []*Post {
	return sortedBy(s.Posts, func(p *Post) string { return p.Name })
}

func (s *State) SortedChannels() []*Channel {
	return sortedBy(s.Channels, func(c *Channel) string { return c.Name })
}

func (s *State) SortedGroups() []*Group {
	return sortedBy(s.Groups, func(g *Group) string { return g.Name })
}

func (s *State) SortedBookmarks() []*Bookmark {
	return sortedBy(s.Bookmarks, func(b *Bookmark) string { return b.Name })
}

func (s *State) SortedSources() []*Source {
	return sortedBy(s.Sources, func(v *Source) string { return v.Name })
}

// SortedItems is every scheduled item, soonest first.
func (s *State) SortedItems() []*Item {
	is := make([]*Item, 0, len(s.Items))
	for _, it := range s.Items {
		is = append(is, it)
	}
	sort.Slice(is, func(i, j int) bool {
		if is[i].At.Equal(is[j].At) {
			return is[i].ID < is[j].ID
		}
		return is[i].At.Before(is[j].At)
	})
	return is
}

// GroupsOf is the names of the groups that hold the post or channel name
// (kind KindPost or KindChannel), sorted.
func (s *State) GroupsOf(kind, name string) []string {
	var gs []string
	for _, g := range s.SortedGroups() {
		members := g.Posts
		if kind == KindChannel {
			members = g.Channels
		}
		for _, m := range members {
			if m == name {
				gs = append(gs, g.Name)
				break
			}
		}
	}
	return gs
}
