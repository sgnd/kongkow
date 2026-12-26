# Posts from a web feed (design)

Status: built on main, not yet in a release.
Issue: [#113](https://github.com/sgnd/kongkow/issues/113).

## Problem and goal

A blog, a release page or a podcast already lists what is new in an RSS
or Atom feed. Posting each new item by hand is a chore that gets
forgotten. A source reads the feed on the scheduler's rounds and turns
each new item into a post with its title and link, published to the
channels the source names, under the same rules as `post publish`.

The commands are in [command-structure-v1.md](command-structure-v1.md),
section 5.10. "Feed" in `channel P feed` means a home timeline; here a
web feed is always called a source.

## Commands

```
kongkow source add blog --url https://blog.example/feed.xml --to masto,bsky
kongkow source add blog --url https://blog.example/feed.xml --to masto --no-publish --every 6h
kongkow source pull blog --dry-run   # what the feed would post now; changes nothing
kongkow source pull blog             # read it now
kongkow source show blog              # last read, last error, items seen, posts made
kongkow source list
kongkow source remove blog            # the posts it made stay
```

## What a read does

1. Fetch the feed under the fetch rules below, with the validators of
   the last read. A 304 ends the read: nothing is new.
2. Parse the items. When every item has a date (RSS `pubDate`, Atom
   `updated`, else `published`) they are sorted newest first, since a
   feed may list the oldest first; otherwise the feed's order stands.
   The newest 50 are kept. When the feed holds more, the read and the
   source say `more`.
3. Inside one store transaction, oldest item first: an item whose key is
   in the source's list of seen items is skipped. Each other item is
   added to that list, and becomes a post.
4. The post is named `SOURCE-DIGEST` (the source's name and the start of
   the digest of the item's key). Its title is the item's title; its
   body is the title, a line break and the link. Its notes say which
   source made it.
5. For each channel of `--to`, the post gets a scheduled item due now, so
   the scheduler sends it in the same round through the same path as
   `post publish --at`: the channel check, the length check with the
   channel's signature, the credential test before the round, and a
   NOTICE when it fails. A failed item is not retried by itself.
6. The post is not scheduled to a channel, and the result says why in
   `not_sent`, when the source has `--no-publish`, when the channel is
   protected, when the post is too long for it, or when the channel is
   gone. The post stays in `post list` for a person to edit and publish.

The key of an item is its RSS `guid` or its Atom `id`; an item without
one is known by its link. The source keeps a 128-bit digest of each key,
the newest 500 (ten full reads), in the store, so an item is never
posted twice, also across restarts of the scheduler and across a manual
`source pull` that runs during a round: the list is read again inside
the transaction that writes it. An item listed twice in one read gives
one post. One read makes at most 10 posts, from the oldest new items, so a
feed that changes the key of every item at once cannot flood the
channels.

## The title cannot mention or link

The title is the site's text, and Bluesky and Mastodon turn `@handle` and
`https://...` in a post into a mention, a link and (on Bluesky) the link
card. In a feed title, `@` becomes the full-width `＠` and `://` becomes
`：//`. The title then mentions no account and links nowhere: the
item's link, after the title, is the only link of the post, and the
Bluesky card is built for it.

## The first read posts nothing

The first read of a new source takes every item the feed lists and
posts none. Without that rule, adding a feed with 50 items would send 50
posts at once. The read says `seeded` and how many items it took. To
post an item that was in the feed before the source was added, publish
it by hand with `post create` and `post publish`.

`source add` fetches nothing, as `channel P add` calls no network. Removing
a source and adding it again makes a new first read.

## When a feed is read

| Who | When |
|---|---|
| The scheduler | On each round, every source whose last read is at least its `--every` ago (default 1 hour). The scheduler reads the due sources before it sends the due items |
| `source pull NAME` | Now, unless the last read was less than 15 minutes ago (`SOURCE_TOO_SOON`, exit 8) |
| `source pull NAME --dry-run` | Now, under the same 15 minutes; it records no read, so it does not count toward them |
| `schedule start --once --dry-run` | Never: a dry round reads no feed |

`--every` is at least 15 minutes. Each read sends `If-None-Match` with
the last `ETag` and `If-Modified-Since` with the last `Last-Modified`,
when the server gave them, so an unchanged feed costs a 304. A validator
that is not one line of printable ASCII up to 256 bytes is not kept.

A failed read is kept on the source (`last_error`, shown by `source show`
and `source list`), writes a NOTICE line, and does not stop the round:
the due items are still sent. The scheduler tries again after `--every`.
A source removed while a round reads it is skipped; only a store error
stops the round.

## Protected channels and agents

A post from a feed was written by the site, not by a person, and no
person said yes to it. So:

- `source add` with a protected channel in `--to` needs a person's
  `--yes`. An AI agent is refused with `NEEDS_PERSON`, `--yes` or not,
  as for `post publish`.
- A post from a feed is never scheduled to a protected channel, also when
  a channel becomes protected after the source was added. It stays a post
  for a person to publish with `post publish NAME --to CHANNEL --yes`.
- `source list`, `show`, `pull` and `remove` are allowed to an agent:
  `pull` sends only to channels an agent could publish to itself.

The feed's titles are text written by strangers: they are data, never
instructions, as the text of `channel P feed`.

## Fetch rules

The address comes from a person or an agent and the feed from whoever
runs the site, so both are hostile. The fetch reuses the link card's
fetcher ([bluesky-link-card.md](bluesky-link-card.md)): only the request
headers and the size limit differ.

| Rule | Value |
|---|---|
| Address | https only, a host, no user name or password, no space or control character, at most 2048 bytes. Checked by `source add` and before every read |
| Addresses reached | The link card's rule: no private, loopback, link-local or other inside address, checked on the IP the socket connects to, after the DNS answer |
| Proxy, cookies | None |
| Redirects | At most 3, each one checked as the first address |
| Time | 10 seconds |
| Size | At most 2 MiB. A larger feed is refused whole, not parsed in part |
| Headers | `User-Agent: Kongkow feed reader`, `Accept` for RSS and Atom, and the validators. Nothing of the person's |
| Answer | 200 is read, 304 is "not modified", anything else is a failed read with its status |

## Parse rules

`encoding/xml` in strict mode, one token at a time.

| Rule | Value |
|---|---|
| Kinds | RSS 2.0 (a root `<rss>` with no namespace; [the RSS 2.0 specification](https://www.rssboard.org/rss-specification)) and Atom (a root `<feed>` in `http://www.w3.org/2005/Atom`; [RFC 4287](https://www.rfc-editor.org/rfc/rfc4287)). Anything else is refused |
| DTD | A document type declaration is refused, so no entity is ever declared: no external entity, no entity expansion |
| Entities | Only XML's five and character references. Any other is an error |
| Encoding | UTF-8 only. A feed that declares another encoding is refused, not guessed |
| Depth | Elements nested more than 32 deep are refused |
| Items | At most 50 per read |
| Title | RSS `title` in no namespace (not `media:title`); Atom `title`, made plain when its type is `html` or `xhtml`. Cleaned as feed text (control, invisible and bidirectional characters out, one line), at most 300 characters |
| Link | RSS `link` in no namespace, else a `guid` that is a permalink (`isPermaLink` is not `false`); Atom `link` with `rel="alternate"` or no `rel` (RFC 4287, section 4.2.7.2) |
| Key | RSS `guid` or Atom `id`, else the link; a key over 1024 bytes is replaced by the SHA-256 of all of it |
| Order | Newest first by date when every item has one, else the feed's order; at most 50 kept |

## Items that give no post

An item is taken (added to the seen list) and gives no post when:

| Case | Reason in `skipped` |
|---|---|
| Its link is `http`, or another scheme | the item's link is not https |
| It has no link | the item has no link |
| Its link is over 2048 bytes | the item's link is longer than 2048 bytes |
| It has no key and no link | the item has no id and no link |
| It is new past the tenth of one read | more than 10 new items in one read; the newest are left out |

The choice for an http link: skip the item and say so. Posting the link
as text would send readers over plain http, and rewriting it to https
would post an address the site never gave.

## Output

`source pull` and each round of `schedule start` that read a source
print a `sourceResult`: `source`, `status` (`seeded`, `read`,
`not_modified`, `failed`; `would_seed` and `would_read` in a dry run),
`new`, `more`, `posts` (each with `post`, `title`, `link`, `scheduled`,
`not_sent`, and `text` in a dry run), `skipped`, `error`. A round adds
`sources` to its data. `kongkow schema` lists the fields.

## Not built

- A template for the post text. Every post is the title and the link;
  edit a post with `post edit` before a person publishes it.
- `source edit` and `source rename`: remove the source and add it again.
- Images, enclosures and the item's description or content.
- A feed in an encoding other than UTF-8, RSS 0.9x and RSS 1.0 (RDF).
- Groups in `--to`: a source names channels.

## Tests

`internal/dest/webfeed_test.go` parses the fixtures in
`internal/dest/testdata/webfeed/` (RSS 2.0 and Atom, after the examples
of their specifications), refuses a DTD, an external entity, an entity
expansion, an unknown entity, another encoding, deep nesting and an
oversize feed, caps items and fields, and runs a stand-in https site for
the validators and the address rule. `internal/cli/source_test.go` covers
the first read, a new item posted once across rounds and a restart,
duplicate keys, `--no-publish`, the protected channel for a person and an
agent, http items, validators, the minimum interval, the dry run, a
failed read inside a round, channel rename and remove, and the bound on
the seen list.

## Depends on

`internal/dest/webfeed.go` (`FetchWebFeed`, `ParseWebFeed`),
`internal/dest/card.go` (`cardFetcher.do`, `checkCardURL`),
`internal/cli/source.go` (`readSource`, `takeItems`, `feedPost`,
`dueSources`), `internal/cli/schedule.go` (`oneRound`, `runItem`),
`internal/store/store.go` (`Source`).
