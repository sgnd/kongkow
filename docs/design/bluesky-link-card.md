# Bluesky link card (design)

Status: built on main, not yet in a release.
Issue: [#112](https://github.com/sgnd/kongkow/issues/112).

## Problem and goal

Bluesky shows a link as plain text unless the post carries a card. The
web app builds one in the browser; a post sent through the API gets one
only when the client attaches it
([website card embeds](https://docs.bsky.app/docs/advanced-guides/posts#website-card-embeds)).
Kongkow builds that card, so a post with a link looks the same as one
written in the app.

## Commands

```
kongkow post publish NAME --to CHANNEL            # card for the first https link
kongkow post publish NAME --to CHANNEL --no-card  # no card
```

- The card is for the first link in the post text, found the way the
  link facets find it (a full stop or bracket at its end is left out).
- A post with images gets no card: a Bluesky post has one embed, and the
  images take it.
- `--no-card` sends the post without a card. A scheduled item keeps that
  choice in its field `no_card`, and a protected channel's approval
  covers it.
- `--dry-run` fetches nothing. Its `detail` says "a link card would be
  attached for URL", or why there would be none (an http link, a private
  address).

## What is sent

An `app.bsky.embed.external` embed with `uri` (the link), `title`
(`og:title`, else `<title>`, else the link), `description`
(`og:description`) and `thumb` (`og:image`, uploaded as a blob through
the same upload as post images).

## Fetch rules

The link comes from post text, so the fetch treats it as hostile.

| Rule | Value |
|---|---|
| Scheme | https only, with the system's certificate checks. No user name or password in the link |
| Addresses | Refused: private, loopback, link-local, multicast, unspecified, shared (100.64/10), documentation, benchmark, reserved, broadcast, unique local (fc00::/7), and NAT64 and 6to4 prefixes. Checked on the IP the socket connects to (`net.Dialer.Control`), after the DNS answer, so DNS rebinding cannot reach an inside host. An IP literal in these ranges is refused before any dial |
| Proxy | None: an environment proxy would make the dial check see the proxy, not the target |
| Redirects | At most 3; each new URL passes the same scheme and address checks |
| Time | 10 seconds for the page and the image together |
| Page | `Content-Type` `text/html`, and the bytes sniff as HTML. Read up to 1 MiB; the rest is cut off |
| Image | `Content-Type` `image/*`, and the bytes sniff as JPEG, PNG, GIF or WebP. At most 1,000,000 bytes (the Bluesky blob limit for post images). The same URL rules as the page |
| Headers | `User-Agent: Kongkow link card`, nothing else of the person's: no cookies, no authorization |
| Parsing | A strict scan of the head: `<meta>` tags and `<title>`, up to `<body>` or `</head>`. Comments, scripts and styles are skipped; nothing runs. Only `og:title`, `og:description`, `og:image` and `<title>` are read, the first of each. The scan is linear in the page: at most 4,096 tags, a tag ends at its first `>`, and a tag over 8 KB is skipped |
| Text | Cleaned as feed text (control and bidirectional characters out, one line), title capped at 300 characters, description at 1,000 |

## Failure

A card that cannot be built never stops the post. The post is sent
without the card, and the result's `warning` says why: "posted without a
link card: REASON". A failed `og:image` keeps the card without a picture
and the warning says "card image skipped: REASON". A scheduled item keeps
the warning in its `result`.

## Tests

`internal/dest/card_test.go` runs a stand-in https site
(`httptest.NewTLSServer`) behind a fake resolver and trusts its
certificate. Production keeps the system resolver, the system roots and
the public-address rule; tests that need the stand-in site let its one
address through, and the private-address tests use the production rule.

## Depends on

`internal/dest/card.go` (`cardFetcher`, `publicAddr`, `scanHead`),
`internal/dest/social.go` (`publishBluesky`), `internal/cli/post.go`
(`sendContent`, `cardPlan`), `internal/cli/schedule.go` (`approval`).
