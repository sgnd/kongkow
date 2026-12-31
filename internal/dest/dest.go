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
	// Link is what the send carries: its handles, and on a later part of
	// a thread chain the parts before it. nil sends with no handle.
	Link *Link
}

// Link is what one send carries to its network: a single post is part 1
// with no parent (docs/design/idempotent-publish.md).
type Link struct {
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
	// Path is the file a folder channel writes, chosen and saved before
	// the write.
	Path string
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
		missing, err := CheckDir(dir)
		if err != nil {
			return nil, err
		}
		if !missing {
			return &Result{Channel: d.Name, Provider: d.Provider, To: dir, Detail: "folder exists"}, nil
		}
		// a test writes nothing: a missing folder is named, and the next
		// publish makes it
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

// FolderHint is the hint of FOLDER_UNUSABLE.
const FolderHint out.Said = "give --dir a folder you can write to, or make that folder first"

// CheckDir checks the folder of a file channel without writing anything:
// it is a folder, or a missing one that can be made, when its nearest
// existing ancestor lets this user write to it. missing says it is not
// there yet. A folder that cannot work is FOLDER_UNUSABLE.
func CheckDir(dir string) (missing bool, err error) {
	fi, err := os.Stat(dir)
	if err == nil {
		if !fi.IsDir() {
			return false, out.Errf(out.ExitError, "FOLDER_UNUSABLE", FolderHint, "%s is not a folder", dir)
		}
		return false, nil
	}
	return true, canBeMade(dir)
}

// canBeMade says whether the missing folder dir can be made, without
// making it: its nearest existing ancestor must be a folder this user may
// write to. A path through a file reads "not exist" on Windows and "not a
// directory" on Unix, so the walk goes up on any error.
func canBeMade(dir string) error {
	p := filepath.Clean(dir)
	for {
		fi, err := os.Stat(p)
		if err == nil {
			switch {
			case !fi.IsDir():
				return out.Errf(out.ExitError, "FOLDER_UNUSABLE", FolderHint, "folder %s cannot be made: %s is not a folder", dir, p)
			case !canMakeIn(p):
				return out.Errf(out.ExitError, "FOLDER_UNUSABLE", FolderHint, "folder %s cannot be made: kongkow cannot write to %s", dir, p)
			}
			return nil
		}
		// a broken symlink stats as missing, but the publish cannot make a
		// folder where it is, at the end of the path or higher up
		if li, lerr := os.Lstat(p); lerr == nil {
			if li.Mode()&os.ModeSymlink != 0 {
				if !errors.Is(err, os.ErrNotExist) {
					return out.Errf(out.ExitError, "FOLDER_UNUSABLE", FolderHint, "folder %s cannot be made: %s is a link to a path kongkow cannot reach", dir, p)
				}
				return out.Errf(out.ExitError, "FOLDER_UNUSABLE", FolderHint, "folder %s cannot be made: %s is a link to a path that does not exist", dir, p)
			}
			return out.Errf(out.ExitError, "FOLDER_UNUSABLE", FolderHint, "folder %s cannot be made: kongkow cannot read what is at %s", dir, p)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return out.Errf(out.ExitError, "FOLDER_UNUSABLE", FolderHint, "folder %s cannot be made: %v", dir, err)
		}
		p = parent
	}
}

func publishFile(d *store.Channel, c Content) (*Result, error) {
	dir := strings.TrimSpace(d.Dir)
	if dir == "" {
		return nil, out.Errorf("a file channel needs --dir DIR")
	}
	if _, err := CheckDir(dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := ""
	if c.Link != nil {
		path = c.Link.Path
	}
	if path == "" {
		var err error
		if path, err = FilePath(d, c.Name, time.Now()); err != nil {
			return nil, err
		}
	}
	if err := inFolder(dir, path); err != nil {
		return nil, err
	}
	if err := writeAt(path, fileBytes(c)); err != nil {
		return nil, err
	}
	return &Result{Channel: d.Name, Provider: d.Provider, To: dir, Path: path, Detail: "wrote file"}, nil
}

// fileBytes is what a folder channel writes for c.
func fileBytes(c Content) []byte {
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
	return []byte(b.String())
}

// FilePath chooses the file a post named name gets in d's folder at now:
// the stamp and the name, or _2, _3 and so on when that name is taken, so
// two posts in the same second never share one. The choice is saved
// before the write, and a resend writes to the same path.
func FilePath(d *store.Channel, name string, now time.Time) (string, error) {
	dir := strings.TrimSpace(d.Dir)
	if dir == "" {
		return "", out.Errorf("a file channel needs --dir DIR")
	}
	// the folder first: a folder that cannot be made says so, with
	// FOLDER_UNUSABLE, not every name tried in it
	if _, err := CheckDir(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name = sanitizeFile(name)
	if name == "" {
		name = "post"
	}
	base := filepath.Join(dir, now.UTC().Format("20060102T150405Z")+"_"+name)
	for i := 1; i <= 1000; i++ {
		path := base + ".md"
		if i > 1 {
			path = base + "_" + strconv.Itoa(i) + ".md"
		}
		_, err := os.Lstat(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
			return path, nil
		case err != nil:
			return "", err
		}
	}
	return "", out.Errorf("%s.md and 1000 numbered names after it already exist", base)
}

// inFolder refuses a saved path that does not lie directly in dir, once
// both are resolved: a changed store cannot make Kongkow read or write
// another file.
func inFolder(dir, path string) error {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	pdir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return err
	}
	if pdir != real || filepath.Base(path) != filepath.Clean(filepath.Base(path)) || !filepath.IsLocal(filepath.Base(path)) {
		return out.Errf(out.ExitPolicy, "CONFIRM_REQUIRED", "look at the folder of the channel; a person publishes the post again with --resume --yes",
			"the saved file %s is not in the folder of the channel", out.Quote(path))
	}
	return nil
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

// writeAt writes data to path, which must not exist yet: never over a
// file, never through a link (openNew refuses one).
func writeAt(path string, data []byte) error {
	f, err := openNew(path)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return out.Errf(out.ExitPolicy, "CONFIRM_REQUIRED", "look at the file; a person publishes the post again with --resume --yes",
				"%s is already there", out.Quote(path))
		}
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
