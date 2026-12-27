// Package dest publishes posts to the channels of Telegram, Mastodon,
// Bluesky, Threads, LinkedIn, Facebook Pages, Instagram professional
// accounts and folders on disk.
package dest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// Content is what gets published.
type Content struct {
	Name  string
	Title string
	Body  string
	Media []string
	Alt   []string // alt text per media file, same order
	// NoCard sends a Bluesky post without a link card, and a Facebook
	// post without its link (post publish --no-card).
	NoCard bool
	// Resume is a Threads or Instagram container made by an earlier send of the same
	// post, younger than 24 hours: it is published instead of a new one.
	Resume string
	// Prepared is told the Threads or Instagram container ID before it is published,
	// so the caller can keep it for a resend; "" when it expired.
	Prepared func(ref string)
	// Chain is set on a part of a thread chain; nil sends one post.
	Chain *ChainLink
}

// ChainLink is what one part of a thread chain carries to its network.
type ChainLink struct {
	// Bluesky: part 1 (root) and the part before (parent), each a record
	// URI and CID; empty on part 1.
	RootURI, RootCID     string
	ParentURI, ParentCID string
	// ParentID is the Mastodon status or Threads post of the part before;
	// empty on part 1.
	ParentID string
	// RKey is the Bluesky record key of this part, set by Kongkow.
	RKey string
	// Key is the Mastodon Idempotency-Key of this part.
	Key string
	// Again: this part may be live from an earlier try. Bluesky reads a
	// record with RKey back when the network refuses it as existing.
	Again bool
	// Replies is how many replies this run still sends on Threads, checked
	// against the reply quota before the part; 0 checks nothing.
	Replies int
}

// Result is one publish outcome.
type Result struct {
	Channel  string
	Provider string
	To       string // the chat, the server or the folder it went to
	Path     string
	URL      string // the live post, when it has a public page
	Detail   string
	// Warning says what was left out of a post that was still sent, such
	// as a link card that could not be built.
	Warning string
	Missing bool // Test: the folder of a file channel does not exist yet
	// Test of a Threads channel: what Meta says about the token, and when
	// Kongkow last wrote it.
	TokenExpiresAt      time.Time
	TokenRefreshedAt    time.Time
	Scopes              []string
	DataAccessExpiresAt time.Time
	// LinkedIn: the member (urn:li:person:ID on a test; the bare ID that
	// userinfo gave on a publish of a channel that had none, for the
	// caller to keep), and the day's calls as Kongkow counts them.
	Member     string
	CallsToday *Quota
	// Facebook and Instagram: the share of the call budget Meta reports
	// used.
	Usage *Usage
	// Instagram: the posts of the rolling 24 hours, from Meta.
	PostsToday *Quota
	// RemoteID is the network's ID of the post, checked to be this
	// account's: a Bluesky at:// URI, a Mastodon status ID, a Threads
	// media ID; "" when the answer held none Kongkow trusts. CID is the
	// Bluesky record's CID.
	RemoteID string
	CID      string
}

// Login is what a channel logs in with: a value, and the user name of a
// password.
type Login struct {
	User  string
	Value string
	// UpdatedAt is when the value was last written; ExpiresAt when the
	// network says it stops working, zero when unknown.
	UpdatedAt time.Time
	ExpiresAt time.Time
}

// ResolveToken turns a credential reference into the login of a channel
// of provider that sends it to host. The CLI passes vault.ResolveFor,
// which refuses a credential that was added for another provider or host.
type ResolveToken func(ref, provider, host string) (Login, error)

// Publish sends content to d. resolve is used for its credential.
func Publish(ctx context.Context, d *store.Channel, c Content, resolve ResolveToken) (*Result, error) {
	switch d.Provider {
	case store.File:
		return publishFile(d, c)
	case store.Telegram:
		return publishTelegram(ctx, d, c, resolve)
	case store.Mastodon:
		return publishMastodon(ctx, d, c, resolve)
	case store.Bluesky:
		return publishBluesky(ctx, d, c, resolve)
	case store.Threads:
		return publishThreads(ctx, d, c, resolve)
	case store.LinkedIn:
		return publishLinkedIn(ctx, d, c, resolve)
	case store.Facebook:
		return publishFacebook(ctx, d, c, resolve)
	case store.Instagram:
		return publishInstagram(ctx, d, c, resolve)
	default:
		return nil, out.Errorf("provider %s is not supported", out.Quote(d.Provider))
	}
}

// Test checks that a channel answers and lets kongkow in, without
// publishing anything.
func Test(ctx context.Context, d *store.Channel, resolve ResolveToken) (*Result, error) {
	switch d.Provider {
	case store.File:
		dir := strings.TrimSpace(d.Dir)
		if dir == "" {
			return nil, out.Errorf("a file channel needs --dir DIR")
		}
		fi, err := os.Stat(dir)
		if err == nil {
			if !fi.IsDir() {
				return nil, out.Errorf("%s is not a directory", dir)
			}
			return &Result{Channel: d.Name, Provider: d.Provider, To: dir, Detail: "folder exists"}, nil
		}
		// a test writes nothing: a missing folder is named, and the next
		// publish makes it, when its nearest existing ancestor lets it
		if err := canBeMade(dir); err != nil {
			return nil, err
		}
		return &Result{Channel: d.Name, Provider: d.Provider, To: dir, Missing: true,
			Detail: "folder " + dir + " does not exist; the next publish makes it"}, nil
	case store.Telegram:
		login, err := needLogin(d, resolve, "bot token")
		if err != nil {
			return nil, err
		}
		me, err := telegramGetMe(ctx, login.Value)
		if err != nil {
			return nil, err
		}
		return &Result{Channel: d.Name, Provider: d.Provider, To: d.Chat, Detail: "bot @" + me}, nil
	case store.Mastodon:
		return testMastodon(ctx, d, resolve)
	case store.Bluesky:
		return testBluesky(ctx, d, resolve)
	case store.Threads:
		return testThreads(ctx, d, resolve)
	case store.LinkedIn:
		return testLinkedIn(ctx, d, resolve)
	case store.Facebook:
		return testFacebook(ctx, d, resolve)
	case store.Instagram:
		return testInstagram(ctx, d, resolve)
	default:
		return nil, out.Errorf("provider %s is not supported", out.Quote(d.Provider))
	}
}

// canBeMade says whether the missing folder dir can be made, without
// making it: its nearest existing ancestor must be a folder this user may
// write to. A path through a file reads "not exist" on Windows and "not a
// directory" on Unix, so the walk goes up on any error.
func canBeMade(dir string) error {
	p := filepath.Clean(dir)
	// a broken symlink stats as missing, but the publish cannot make a
	// folder where it is
	if fi, err := os.Lstat(p); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return out.Errorf("folder %s cannot be made: it is a link to a path that does not exist", dir)
		}
		return out.Errorf("folder %s cannot be made: something is there that kongkow cannot read", dir)
	}
	for {
		fi, err := os.Stat(p)
		if err == nil {
			switch {
			case !fi.IsDir():
				return out.Errorf("folder %s cannot be made: %s is not a folder", dir, p)
			case !canMakeIn(p):
				return out.Errorf("folder %s cannot be made: kongkow cannot write to %s", dir, p)
			}
			return nil
		}
		parent := filepath.Dir(p)
		if parent == p {
			return out.Errorf("folder %s cannot be made: %w", dir, err)
		}
		p = parent
	}
}

func publishFile(d *store.Channel, c Content) (*Result, error) {
	dir := strings.TrimSpace(d.Dir)
	if dir == "" {
		return nil, out.Errorf("a file channel needs --dir DIR")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	name := sanitizeFile(c.Name)
	if name == "" {
		name = "post"
	}
	base := filepath.Join(dir, stamp+"_"+name)
	var b strings.Builder
	if c.Title != "" {
		b.WriteString("# " + c.Title + "\n\n")
	}
	b.WriteString(c.Body)
	if !strings.HasSuffix(c.Body, "\n") {
		b.WriteByte('\n')
	}
	if len(c.Media) > 0 {
		b.WriteString("\n## Media\n")
		for _, m := range c.Media {
			b.WriteString("- " + m + "\n")
		}
	}
	path, err := writeNew(base, ".md", []byte(b.String()))
	if err != nil {
		return nil, err
	}
	return &Result{Channel: d.Name, Provider: d.Provider, To: dir, Path: path, Detail: "wrote file"}, nil
}

func sanitizeFile(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == ' ' || r == '.':
			b.WriteByte('_')
		}
	}
	return b.String()
}

// writeNew writes data to base+ext, or to base_2+ext, base_3+ext and so on
// when that name is taken: two posts in the same second never overwrite.
func writeNew(base, ext string, data []byte) (string, error) {
	for i := 1; i <= 1000; i++ {
		path := base + ext
		if i > 1 {
			path = base + "_" + strconv.Itoa(i) + ext
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := f.Write(data); err != nil {
			f.Close()
			return "", err
		}
		return path, f.Close()
	}
	return "", out.Errorf("%s%s and 1000 numbered names after it already exist", base, ext)
}
