# Direct messages (design)

Status: built in the release after v1.1.0, against each provider's
documented API. Live proof waits for real accounts: every answer in the
tests is a stand-in built from the documented response shape.
Issue: [#100](https://github.com/sgnd/kongkow/issues/100).

## Problem and goal

A person, or their agent, wants to read the direct messages of an account
Kongkow already holds a login for, and answer one, without opening the
network. This adds a read (`messages`) and a write (`reply`) on Mastodon
and Bluesky. Not in scope: starting a new conversation, saved replies sent by
themselves, and Telegram (below). Comments on one's own posts have their
own design: [comments.md](comments.md).

## Commands

```
kongkow channel mastodon|bluesky messages NAME [--conversation ID] [--limit N] [--cursor CURSOR]
kongkow channel mastodon|bluesky reply    NAME --conversation ID --text TEXT
```

- They sit under the provider, like `feed`: each uses the channel's own
  credential. `messages` and `reply` join the closed list of verbs in
  section 3 of [command-structure-v1.md](command-structure-v1.md).
- `messages` without `--conversation` lists conversations, newest first,
  each with its last message and its unread count. With
  `--conversation ID` it lists the messages of that conversation, newest
  first.
- `--limit N`: 1 to 40, default 20, as `feed`. `--cursor`: the
  `next_cursor` of the page before, checked against the same patterns as
  `feed` before any call.
- `--conversation ID` is checked before any call: a Mastodon status ID
  (1 to 64 of `A-Za-z0-9_-`) or a Bluesky convo ID (1 to 128 of
  `A-Za-z0-9_-`). It goes into a URL path on Mastodon, so `/` and `.`
  are refused.
- `--text` for a reply: not blank, no control, invisible or direction
  character, at most one empty line in a row (the same rule as the
  cleaning of feed text), and within the network's limit: 500 characters
  on Mastodon with the mentions Kongkow adds, 1000 characters and
  10000 bytes on Bluesky.
- `--dry-run`: `messages` prints `action: would_read`, `reply` prints
  `action: would_send`. Neither sends anything.

## A reply is a write

`reply` follows the rules of `post publish`, through the same function
(`protectChannel`):

| Who | Channel not protected | Protected channel |
|---|---|---|
| a person | sent | needs `--yes` (`PROTECTED_CHANNEL`, exit 6) |
| an AI agent | sent | refused, also with `--yes` (`NEEDS_PERSON`, exit 6) |

An agent therefore cannot send where a post would be refused. The check
runs before the dry run and before any call. The command carries the
`depends` rule in `kongkow schema`, as `post publish`. Each sent or failed
reply is written to the audit log with the channel and the conversation,
never the text.

`messages` reads only, so an agent may run it on any channel, as `feed`.

## Output

Data, in the envelope of every command:

| Field | Meaning |
|---|---|
| `channel`, `provider` | the channel |
| `conversations[]` | `id` (what `--conversation` takes), `with[]` (`@handle` of the others), `unread`, `last` (a message) |
| `conversation` | with `--conversation`: the ID read |
| `messages[]` | `id`, `from` (`@handle`), `from_name`, `sent_at`, `text`, `url` (https only, Mastodon) |
| `next_cursor` | for the next, older page; empty at the end |
| `untrusted` | always `true` |

A reply prints `conversation`, `id`, `to[]` (the mentions on Mastodon) and
`url` when the instance gives one on its own host.

Message text is cleaned exactly as feed text ([read-feed.md](read-feed.md),
"Feed text is data"): Mastodon HTML through the same small parser, then
the same removal of control, invisible and direction characters, the same
5000-character cut; names on one line; links https only. Text output marks
every line of a message with `  | `. A deleted Bluesky message keeps its
place with empty text.

## Mastodon

Mastodon has no separate message system: a direct message is a status with
`visibility: direct`, delivered only to the accounts it mentions.

| Step | Call | Doc |
|---|---|---|
| list | `GET /api/v1/conversations?limit=N[&max_id=CURSOR]` | https://docs.joinmastodon.org/methods/conversations/#get, entity https://docs.joinmastodon.org/entities/Conversation/ |
| read one | `GET /api/v1/statuses/:id`, then `GET /api/v1/statuses/:id/context` | https://docs.joinmastodon.org/methods/statuses/#get, https://docs.joinmastodon.org/methods/statuses/#context |
| reply | `GET /api/v1/statuses/:id`, `GET /api/v1/accounts/verify_credentials`, then `POST /api/v1/statuses` with `status`, `in_reply_to_id` and `visibility: direct` | https://docs.joinmastodon.org/methods/statuses/#create, https://docs.joinmastodon.org/methods/accounts/#verify_credentials |

- Scopes: `read:statuses` (or `read`) to read, `write:statuses` to reply.
  A token without one is refused by the instance (`REMOTE_REFUSED`).
- The conversation ID Kongkow shows is the ID of its newest status
  (`last_status.id`), not the Conversation's own `id`: a reply needs a
  status to answer, and the context call needs one to read. A
  conversation without a last status is left out.
- Reading one conversation reads the thread of that status and keeps only
  direct statuses, newest first: a public reply in the same thread is no
  message. The thread comes whole, so `--cursor` is refused with
  `--conversation` on Mastodon.
- A status that is not direct is refused by both `messages` and `reply`:
  Kongkow never answers a public post through `reply`.
- A reply mentions the author and every mentioned account of the status
  answered, except the channel's own account, so it reaches the same
  people. Each name goes into the sent text only when it is a plain
  `user` or `user@host`; any other name stops the reply and nothing is
  sent.

## Bluesky

Direct messages are a separate service, reached through the account's PDS
with the proxy header `atproto-proxy: did:web:api.bsky.chat#bsky_chat`.

| Step | Call | Doc |
|---|---|---|
| login | `com.atproto.server.createSession` | https://docs.bsky.app/docs/api/com-atproto-server-create-session |
| list | `GET chat.bsky.convo.listConvos?limit=N[&cursor=CURSOR]` | https://docs.bsky.app/docs/api/chat-bsky-convo-list-convos |
| read one | `GET chat.bsky.convo.getConvo?convoId=ID` (member names), `GET chat.bsky.convo.getMessages?convoId=ID&limit=N[&cursor=CURSOR]` | https://docs.bsky.app/docs/api/chat-bsky-convo-get-convo, https://docs.bsky.app/docs/api/chat-bsky-convo-get-messages |
| reply | `POST chat.bsky.convo.sendMessage` with `convoId` and `message.text` | https://docs.bsky.app/docs/api/chat-bsky-convo-send-message |

- An app password reaches direct messages only when it was made with
  "Allow access to your direct messages". Without it the chat service
  refuses the call; Kongkow's error says so and names
  `kongkow credential password edit NAME`, which a person runs with a new
  app password.
- A convo whose ID does not match the pattern above is left out of the
  list, since `--conversation` could not take it back.
- A reply sends plain text only, without facets.

## Telegram: no read, no reply in this change

A bot cannot list its private chats. The Bot API has no call for it; what
it gives is `getUpdates` (https://core.telegram.org/bots/api#getupdates),
or a webhook (https://core.telegram.org/bots/api#setwebhook). Evidence
from that page:

- "Incoming updates are stored on the server until the bot receives them
  either way, but they will not be kept longer than 24 hours."
- An update is confirmed, and gone for every reader, as soon as
  `getUpdates` is called with an `offset` higher than its `update_id`.
- `getUpdates` "will not work if an outgoing webhook is set up".

So a Kongkow read would either take updates away from another program
that uses the same bot (with `offset`), or show the same updates again and
again and lose all of them after 24 hours (without it), and it fails
outright beside a webhook. That is the reason [read-feed.md](read-feed.md)
gave for no Telegram feed, and it holds here: a read of private chats is
not sound for a tool that does not own the bot.

A reply through `sendMessage` (https://core.telegram.org/bots/api#sendmessage)
to a known chat ID is technically fine, but Kongkow would have no sound way
to learn that ID or the message to answer (both come only from
`getUpdates`), and a free `--chat` on a reply would let an agent send to a
chat a person never set, where `channel telegram edit --chat` is person
only. Sending to the chat a Telegram channel already holds is what
`post publish` does. So Telegram has neither `messages` nor `reply`; the
word is a usage error there, as `feed` is.

What would change this: a Kongkow that owns the bot's updates (a
scheduler that reads `getUpdates` as the only reader and keeps them
locally), which is its own design.

## Errors and exit codes

The existing contract, nothing new:

| Case | Code | Exit |
|---|---|---|
| bad `--limit`, `--cursor`, `--conversation` or `--text`, a provider without messages | `USAGE` | 2 |
| unknown channel | `CHANNEL_NOT_FOUND` | 3 |
| reply on a protected channel without `--yes` | `PROTECTED_CHANNEL` | 6 |
| reply by an AI agent on a protected channel | `NEEDS_PERSON` | 6 |
| the network refuses (scope, DM permission, not a member) | `REMOTE_REFUSED` | 5 |
| no connection | `CONNECT_FAILED` | 4 |
| timeout | `TIMEOUT` | 7 |
| a status that is not direct, a strange participant name | `ERROR` | 1 |

## Assumptions

- Mastodon pages conversations by the ID of their last status: the
  server's `Link` header gives `max_id` of the last conversation's last
  status, which is what `next_cursor` holds. If an instance pages by
  another ID, `--cursor` returns the wrong page but never another
  account's data.
- The Bluesky PDS keeps proxying `chat.bsky.convo.*` to the chat service
  for a session made with an app password that has DM access. If it stops,
  the calls fail with `REMOTE_REFUSED`.
