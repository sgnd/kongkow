# Get the credentials for a channel

Where the secret for a Telegram, Mastodon or Bluesky channel comes from, and
how to hand it to Kongkow. A channel to a folder needs none. For Threads,
LinkedIn, Facebook and Instagram (since v1.2.0, not yet proven with a real
account),
`kongkow channel PROVIDER add --help` lists the steps on the network's side.

The steps on each network's side were read on 2026-12-31 in its own
documentation or, for Mastodon and Bluesky, the source of its web app. A
network can rename a menu after that.

## Before you start

- A person does these steps. An AI agent that adds a credential or one of
  these channels gets `NEEDS_PERSON` (exit 6).
- By default the vault key is a file beside the vault, so keep no real token
  in it on a computer where an AI agent runs as your user.
  [SECURITY.md](../SECURITY.md) says what the vault does and does not
  protect.
- `kongkow credential ... add` asks for the value at a hidden prompt
  (`Value:`). Paste it there, never on the command line.

## Telegram: a bot token and a chat ID

A bot sends the posts, so you need the bot's token and the chat it posts to.

1. In Telegram, open [@BotFather](https://t.me/BotFather) and send `/newbot`.
2. Answer with a name and a username that ends in `bot`. BotFather replies
   with the token. Anyone who has it controls the bot; `/token` in BotFather
   makes a new one.
3. Let the bot reach the chat:
   - a channel: add the bot as an administrator that may post messages;
   - a group: add the bot to it;
   - a private chat: open the bot and send it a message first, because a bot
     cannot start a conversation.
4. Find the chat ID. For a public channel it is the channel's username with
   the `@`, such as `@example_channel`. For any other chat, send a new
   message there, then ask Telegram what the bot received (macOS or Linux):

   ```bash
   {
     printf 'Bot token: '; read -rs TOKEN; echo
     printf 'url = "https://api.telegram.org/bot%s/getUpdates"\n' "$TOKEN" | curl -sS --config -
     unset TOKEN
   }
   ```

   Copy it whole, braces included: the shell then reads all of it before it
   asks for the token. Paste the token only while `Bot token:` waits, or it
   lands at the prompt and in your shell history. If that happens, make a new
   token with `/token` in BotFather.

   In the answer, `"chat":{"id":...}` holds the chat ID; keep the minus sign
   when it has one. Telegram keeps these updates for at most 24 hours, and
   the call does not work for a bot that has a webhook. In a group a bot may
   not receive every message; a command that names it, such as
   `/start@example_bot`, reaches it.
5. Add both to Kongkow, with your chat ID in place of `CHAT_ID`:

   ```bash
   kongkow credential token add tg_bot --provider telegram
   kongkow channel telegram add tg --chat CHAT_ID --credential tg_bot
   kongkow channel telegram test tg
   ```

The test checks the token and names the bot. It does not check the chat ID:
a wrong one shows at the first publish.

Telegram's own pages: [create a bot](https://core.telegram.org/bots/features#creating-a-new-bot),
[getUpdates](https://core.telegram.org/bots/api#getupdates).

## Mastodon: an access token

1. Log in to your instance in a browser and open **Preferences**, then
   **Development**, then **New application**.
2. Give the application a name and leave the redirect URI as it is.
3. Choose the scopes:

   | Scope | Kongkow uses it to |
   |---|---|
   | `profile` (`read:accounts` before Mastodon 4.3) | test the token, which a dry run and the scheduler do too |
   | `write:statuses` | publish and reply |
   | `write:media` | upload images |
   | `read:statuses` | read the feed, direct messages and comments, and check whether a post is live after a lost answer |

4. Submit, open the application again and copy **Your access token**. The
   client key and the client secret on that page are not needed.
5. Add it to Kongkow, with your instance's address in both lines (https
   only):

   ```bash
   kongkow credential token add masto --provider mastodon --server https://mastodon.social
   kongkow channel mastodon add masto --server https://mastodon.social --credential masto
   kongkow channel mastodon test masto
   ```

When you change the scopes later, Mastodon replaces the token: copy the new
one and run `kongkow credential token edit masto`.

Mastodon's own page: [OAuth scopes](https://docs.joinmastodon.org/api/oauth-scopes/).

## Bluesky: an app password

An app password logs in like your main password, but cannot delete the
account or change how you log in. Kongkow works with accounts on
bsky.social.

1. In Bluesky, open **Settings**, then **Privacy and security**, then
   **App passwords**.
2. Choose **Add App Password** and give it a name.
3. Tick **Allow access to your direct messages** only if you want
   `kongkow channel bluesky messages` and `reply --conversation` to reach
   them. Posts, `feed` and `reply --comment` work without it.
4. Copy the password, which looks like `xxxx-xxxx-xxxx-xxxx`. Bluesky shows
   it once.
5. Add it to Kongkow, with your handle in place of `you.bsky.social`:

   ```bash
   kongkow credential password add bsky --user you.bsky.social
   kongkow channel bluesky add bsky --credential bsky
   kongkow channel bluesky test bsky
   ```

Bluesky's own page: [app passwords in the AT Protocol](https://atproto.com/specs/xrpc#app-passwords).

## Replace or remove a credential

`kongkow credential token edit NAME` (or `credential password edit NAME`)
takes a new value, and the channels that use it keep working.
`kongkow credential token remove NAME` takes it out of the vault; revoke it
on the network too, since a removed token still works there until you do.
