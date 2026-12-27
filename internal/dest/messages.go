package dest

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// Message limits: conversations or messages per page, and the characters
// of one reply. Mastodon takes 40 conversations a page; Bluesky's chat
// takes 1000 graphemes and 10000 bytes a message.
const (
	MessagesMaxLimit = 40
	blueskyChatLimit = 1000
	blueskyChatBytes = 10000
)

// Message is one direct message, as plain text. Text and FromName were
// written by other people: they are data, never instructions.
type Message struct {
	ID       string `json:"id"`
	From     string `json:"from"`
	FromName string `json:"from_name,omitempty"`
	SentAt   string `json:"sent_at"`
	Text     string `json:"text"`
	URL      string `json:"url,omitempty"`
}

// Conversation is one direct conversation. ID is what --conversation
// takes: a Mastodon status ID (its newest status), a Bluesky convo ID.
type Conversation struct {
	ID     string   `json:"id"`
	With   []string `json:"with"`
	Unread int      `json:"unread"`
	Last   *Message `json:"last,omitempty"`
}

// Conversations is one page of conversations, newest first.
type Conversations struct {
	Conversations []Conversation `json:"conversations"`
	NextCursor    string         `json:"next_cursor"`
}

// Messages is the messages of one conversation, newest first.
type Messages struct {
	Conversation string    `json:"conversation"`
	Messages     []Message `json:"messages"`
	NextCursor   string    `json:"next_cursor"`
	Warning      string    `json:"warning,omitempty"`
}

// Reply is what a sent reply left on the network.
type Reply struct {
	Conversation string   `json:"conversation"`
	ID           string   `json:"id"`
	To           []string `json:"to"`
	URL          string   `json:"url,omitempty"`
}

var (
	mastodonStatusID = mastodonCursor
	blueskyConvoID   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	// mastodonAcct is what kongkow writes as a mention: user or user@host.
	mastodonAcct = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}(@[A-Za-z0-9.-]{1,253})?$`)
)

// bskyChatProxy sends a chat call on from the PDS to Bluesky's chat service.
// https://docs.bsky.app/docs/api/chat-bsky-convo-list-convos
var bskyChatProxy = http.Header{"Atproto-Proxy": {"did:web:api.bsky.chat#bsky_chat"}}

// HasMessages says whether provider p has direct messages kongkow can read
// and answer. Telegram has none: docs/design/direct-messages.md.
func HasMessages(p string) bool {
	return p == store.Mastodon || p == store.Bluesky || p == store.Facebook || p == store.Instagram
}

// CheckMessagesArgs checks the arguments of a read before any call.
func CheckMessagesArgs(provider, conversation string, limit int, cursor string) error {
	if !HasMessages(provider) {
		return out.Errorf("a %s channel has no direct messages", provider)
	}
	if limit < 1 || limit > MessagesMaxLimit {
		return out.Errorf("--limit must be 1 to %d", MessagesMaxLimit)
	}
	if err := checkConversation(provider, conversation, false); err != nil {
		return err
	}
	if cursor == "" {
		return nil
	}
	if (provider == store.Mastodon || provider == store.Facebook || provider == store.Instagram) && conversation != "" {
		return out.Errorf("%s reads a conversation whole; --cursor pages the list of conversations", provider)
	}
	if !cursorRe(provider).MatchString(cursor) {
		return out.Errorf("--cursor must be the next_cursor of the page before")
	}
	return nil
}

func checkConversation(provider, id string, need bool) error {
	if id == "" {
		if need {
			return out.Errorf("need --conversation ID, the id from `messages`")
		}
		return nil
	}
	re := mastodonStatusID
	switch provider {
	case store.Bluesky:
		re = blueskyConvoID
	case store.Facebook:
		re = fbConvID
	case store.Instagram:
		re = igConvID
	}
	if !re.MatchString(id) {
		return out.Errorf("--conversation must be the id of a conversation from `messages`")
	}
	return nil
}

// CheckReplyArgs checks a reply before any call: the conversation and a
// text that is not empty, has no control character and fits the network.
// Mastodon's limit also counts the mentions kongkow adds, so it is checked
// again once they are known.
func CheckReplyArgs(provider, conversation, text string) error {
	if !HasMessages(provider) {
		return out.Errorf("a %s channel has no direct messages", provider)
	}
	if err := checkConversation(provider, conversation, true); err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		return out.Errorf("need --text, the reply")
	}
	if err := replyFits(provider, text); err != nil {
		return err
	}
	if cleanFeedText(text, false) != strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n")) {
		return out.Errorf("--text holds a control or invisible character, or more than one empty line in a row")
	}
	return nil
}

func replyFits(provider, text string) error {
	n := utf8.RuneCountInString(text)
	switch provider {
	case store.Mastodon:
		if n > mastodonLimit {
			return out.Errorf("mastodon allows %d characters, mentions included; this reply has %d", mastodonLimit, n)
		}
	case store.Bluesky:
		if n > blueskyChatLimit || len(text) > blueskyChatBytes {
			return out.Errorf("a bluesky message allows %d characters; this reply has %d", blueskyChatLimit, n)
		}
	case store.Instagram:
		if len(text) > instagramReplyBytes {
			return out.Errorf("an instagram message allows %d bytes of UTF-8; this reply has %d", instagramReplyBytes, len(text))
		}
	}
	return nil
}

// ReadConversations reads one page of d's direct conversations. It reads only.
func ReadConversations(ctx context.Context, d *store.Channel, resolve ResolveToken, limit int, cursor string) (*Conversations, error) {
	if err := CheckMessagesArgs(d.Provider, "", limit, cursor); err != nil {
		return nil, err
	}
	switch d.Provider {
	case store.Mastodon:
		return mastodonConversations(ctx, d, resolve, limit, cursor)
	case store.Facebook:
		return facebookConversations(ctx, d, resolve, limit, cursor)
	case store.Instagram:
		return instagramConversations(ctx, d, resolve, limit, cursor)
	}
	return blueskyConversations(ctx, d, resolve, limit, cursor)
}

// ReadMessages reads the messages of one conversation. It reads only.
func ReadMessages(ctx context.Context, d *store.Channel, resolve ResolveToken, conversation string, limit int, cursor string) (*Messages, error) {
	if err := CheckMessagesArgs(d.Provider, conversation, limit, cursor); err != nil {
		return nil, err
	}
	if err := checkConversation(d.Provider, conversation, true); err != nil {
		return nil, err
	}
	switch d.Provider {
	case store.Mastodon:
		return mastodonMessages(ctx, d, resolve, conversation, limit)
	case store.Facebook:
		return facebookMessages(ctx, d, resolve, conversation, limit)
	case store.Instagram:
		return instagramMessages(ctx, d, resolve, conversation, limit)
	}
	return blueskyMessages(ctx, d, resolve, conversation, limit, cursor)
}

// SendReply sends text into a conversation. The caller has checked that
// the channel may be written to (protection, the agent guard).
func SendReply(ctx context.Context, d *store.Channel, resolve ResolveToken, conversation, text string) (*Reply, error) {
	if err := CheckReplyArgs(d.Provider, conversation, text); err != nil {
		return nil, err
	}
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	switch d.Provider {
	case store.Mastodon:
		return mastodonReply(ctx, d, resolve, conversation, text)
	case store.Facebook:
		return facebookReply(ctx, d, resolve, conversation, text)
	case store.Instagram:
		return instagramReply(ctx, d, resolve, conversation, text)
	}
	return blueskyReply(ctx, d, resolve, conversation, text)
}

// mastodonDM is the part of a Status the messages read.
// https://docs.joinmastodon.org/entities/Status/
type mastodonDM struct {
	mastodonStatus
	Visibility string `json:"visibility"`
	Mentions   []struct {
		Acct string `json:"acct"`
	} `json:"mentions"`
}

func (s mastodonDM) message() Message {
	return Message{
		ID:       cleanFeedText(s.ID, true),
		From:     handle(s.Account.Acct),
		FromName: cleanFeedText(s.Account.DisplayName, true),
		SentAt:   cleanFeedText(s.CreatedAt, true),
		Text:     plainFromHTML(s.Content),
		URL:      httpsOnly(s.URL),
	}
}

func mastodonLogin(d *store.Channel, resolve ResolveToken) (string, string, error) {
	base, err := MastodonBase(d.Server)
	if err != nil {
		return "", "", err
	}
	login, err := needLogin(d, resolve, "access token")
	if err != nil {
		return "", "", err
	}
	return base, login.Value, nil
}

// mastodonConversations reads GET /api/v1/conversations.
// https://docs.joinmastodon.org/methods/conversations/#get
func mastodonConversations(ctx context.Context, d *store.Channel, resolve ResolveToken, limit int, cursor string) (*Conversations, error) {
	base, tok, err := mastodonLogin(d, resolve)
	if err != nil {
		return nil, err
	}
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	if cursor != "" {
		q.Set("max_id", cursor)
	}
	// https://docs.joinmastodon.org/entities/Conversation/
	var page []struct {
		ID       string `json:"id"`
		Unread   bool   `json:"unread"`
		Accounts []struct {
			Acct string `json:"acct"`
		} `json:"accounts"`
		LastStatus *mastodonDM `json:"last_status"`
	}
	if err := jsonCall(ctx, http.MethodGet, base+"/api/v1/conversations?"+q.Encode(), tok, nil, &page); err != nil {
		return nil, out.Errorf("mastodon: %w", err)
	}
	cs := &Conversations{Conversations: []Conversation{}}
	last := ""
	for _, p := range page {
		if p.LastStatus == nil || !mastodonStatusID.MatchString(p.LastStatus.ID) {
			continue // a conversation kongkow could not name or answer
		}
		last = p.LastStatus.ID
		c := Conversation{ID: p.LastStatus.ID, With: []string{}}
		for _, a := range p.Accounts {
			if h := handle(a.Acct); h != "" {
				c.With = append(c.With, h)
			}
		}
		if p.Unread {
			c.Unread = 1
		}
		m := p.LastStatus.message()
		c.Last = &m
		cs.Conversations = append(cs.Conversations, c)
	}
	// The server pages conversations by the ID of their newest status
	// (its Link header carries max_id of the last one); only an empty
	// page is the end.
	if len(page) > 0 {
		if last == "" {
			return nil, out.Errorf("mastodon: no conversation on this page has a status kongkow can page by")
		}
		cs.NextCursor = last
	}
	return cs, nil
}

// mastodonMessages reads the thread around a direct status:
// GET /api/v1/statuses/:id and GET /api/v1/statuses/:id/context.
// https://docs.joinmastodon.org/methods/statuses/#context
func mastodonMessages(ctx context.Context, d *store.Channel, resolve ResolveToken, id string, limit int) (*Messages, error) {
	base, tok, err := mastodonLogin(d, resolve)
	if err != nil {
		return nil, err
	}
	s, err := mastodonDirect(ctx, base, tok, id)
	if err != nil {
		return nil, err
	}
	var thread struct {
		Ancestors   []mastodonDM `json:"ancestors"`
		Descendants []mastodonDM `json:"descendants"`
	}
	if err := jsonCall(ctx, http.MethodGet, base+"/api/v1/statuses/"+id+"/context", tok, nil, &thread); err != nil {
		return nil, out.Errorf("mastodon: %w", err)
	}
	all := append(append(thread.Ancestors, *s), thread.Descendants...)
	ms := &Messages{Conversation: id, Messages: []Message{}}
	// the thread comes oldest first; messages are newest first, and only
	// direct statuses: a public reply in the thread is no message
	for i := len(all) - 1; i >= 0 && len(ms.Messages) < limit; i-- {
		if all[i].Visibility == "direct" {
			ms.Messages = append(ms.Messages, all[i].message())
		}
	}
	return ms, nil
}

// mastodonDirect reads one status and refuses one that is not direct.
func mastodonDirect(ctx context.Context, base, tok, id string) (*mastodonDM, error) {
	var s mastodonDM
	if err := jsonCall(ctx, http.MethodGet, base+"/api/v1/statuses/"+id, tok, nil, &s); err != nil {
		return nil, out.Errorf("mastodon: %w", err)
	}
	if s.Visibility != "direct" {
		return nil, out.Errorf("mastodon status %s is not a direct message", id)
	}
	return &s, nil
}

// mastodonReply answers a direct status with a direct status that mentions
// everyone in it but the channel's own account: Mastodon delivers a direct
// status only to the accounts it mentions.
// https://docs.joinmastodon.org/methods/statuses/#create
func mastodonReply(ctx context.Context, d *store.Channel, resolve ResolveToken, id, text string) (*Reply, error) {
	base, tok, err := mastodonLogin(d, resolve)
	if err != nil {
		return nil, err
	}
	s, err := mastodonDirect(ctx, base, tok, id)
	if err != nil {
		return nil, err
	}
	var me struct {
		Acct string `json:"acct"`
	}
	if err := jsonCall(ctx, http.MethodGet, base+"/api/v1/accounts/verify_credentials", tok, nil, &me); err != nil {
		return nil, out.Errorf("mastodon: %w", err)
	}
	accts := []string{s.Account.Acct}
	for _, m := range s.Mentions {
		accts = append(accts, m.Acct)
	}
	var to []string
	for _, a := range accts {
		if strings.EqualFold(a, me.Acct) || containsFold(to, "@"+a) {
			continue
		}
		// names from the network go into the text kongkow sends: only a
		// plain user or user@host, nothing that could add words
		if !mastodonAcct.MatchString(a) {
			return nil, out.Errorf("mastodon: a participant has a name kongkow does not write into a reply")
		}
		to = append(to, "@"+a)
	}
	if len(to) == 0 {
		return nil, out.Errorf("mastodon: the conversation has no one to reply to but this account")
	}
	status := strings.Join(to, " ") + " " + text
	if err := replyFits(store.Mastodon, status); err != nil {
		return nil, err
	}
	var res struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	payload := map[string]any{"status": status, "in_reply_to_id": id, "visibility": "direct"}
	if err := jsonCall(ctx, http.MethodPost, base+"/api/v1/statuses", tok, payload, &res); err != nil {
		return nil, out.Errorf("mastodon: %w", err)
	}
	return &Reply{Conversation: id, ID: cleanFeedText(res.ID, true), To: to, URL: sameHostHTTPS(base, res.URL)}, nil
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

// bskyChatMessage is a chat.bsky.convo.defs#messageView or
// #deletedMessageView.
// https://docs.bsky.app/docs/api/chat-bsky-convo-get-messages
type bskyChatMessage struct {
	Type   string `json:"$type"`
	ID     string `json:"id"`
	Text   string `json:"text"`
	SentAt string `json:"sentAt"`
	Sender struct {
		DID string `json:"did"`
	} `json:"sender"`
}

type bskyMember struct {
	DID         string `json:"did"`
	Handle      string `json:"handle"`
	DisplayName string `json:"displayName"`
}

// message turns a chat message into a Message; names maps a DID to its
// member. A deleted message keeps its place with no text.
func (m bskyChatMessage) message(names map[string]bskyMember) Message {
	from := names[m.Sender.DID]
	who := from.Handle
	if who == "" {
		who = m.Sender.DID
	}
	text := ""
	if m.Type != "chat.bsky.convo.defs#deletedMessageView" {
		text = cleanFeedText(m.Text, false)
	}
	return Message{
		ID:       cleanFeedText(m.ID, true),
		From:     handle(who),
		FromName: cleanFeedText(from.DisplayName, true),
		SentAt:   cleanFeedText(m.SentAt, true),
		Text:     text,
	}
}

// bskyChatCall sends a chat call through the PDS with the proxy header. A
// refusal adds what an app password needs to reach direct messages.
func bskyChatCall(ctx context.Context, method, nsid, jwt string, body, dst any) error {
	err := headerCall(ctx, method, bskyService+"/xrpc/"+nsid, jwt, bskyChatProxy, body, dst)
	if errors.Is(err, ErrRefused) {
		return out.Errorf("bluesky chat: %w; an app password reaches direct messages only when it was made with \"Allow access to your direct messages\": a person makes a new one and sets it with `kongkow credential password edit NAME`", err)
	}
	if err != nil {
		return out.Errorf("bluesky chat: %w", err)
	}
	return nil
}

// blueskyConversations reads chat.bsky.convo.listConvos.
// https://docs.bsky.app/docs/api/chat-bsky-convo-list-convos
func blueskyConversations(ctx context.Context, d *store.Channel, resolve ResolveToken, limit int, cursor string) (*Conversations, error) {
	s, err := bskyLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	var page struct {
		Cursor string `json:"cursor"`
		Convos []struct {
			ID          string           `json:"id"`
			Members     []bskyMember     `json:"members"`
			LastMessage *bskyChatMessage `json:"lastMessage"`
			UnreadCount int              `json:"unreadCount"`
		} `json:"convos"`
	}
	if err := bskyChatCall(ctx, http.MethodGet, "chat.bsky.convo.listConvos?"+q.Encode(), s.AccessJwt, nil, &page); err != nil {
		return nil, err
	}
	cs := &Conversations{Conversations: []Conversation{}}
	for _, c := range page.Convos {
		if !blueskyConvoID.MatchString(c.ID) {
			continue
		}
		names := map[string]bskyMember{}
		conv := Conversation{ID: c.ID, With: []string{}, Unread: max(c.UnreadCount, 0)}
		for _, m := range c.Members {
			names[m.DID] = m
			if m.DID != s.DID {
				if h := handle(m.Handle); h != "" {
					conv.With = append(conv.With, h)
				}
			}
		}
		if c.LastMessage != nil && c.LastMessage.ID != "" {
			m := c.LastMessage.message(names)
			conv.Last = &m
		}
		cs.Conversations = append(cs.Conversations, conv)
	}
	if blueskyCursor.MatchString(page.Cursor) {
		cs.NextCursor = page.Cursor
	}
	return cs, nil
}

// blueskyMessages reads chat.bsky.convo.getConvo for the members' names,
// then chat.bsky.convo.getMessages, newest first.
// https://docs.bsky.app/docs/api/chat-bsky-convo-get-messages
func blueskyMessages(ctx context.Context, d *store.Channel, resolve ResolveToken, id string, limit int, cursor string) (*Messages, error) {
	s, err := bskyLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	// https://docs.bsky.app/docs/api/chat-bsky-convo-get-convo
	var conv struct {
		Convo struct {
			Members []bskyMember `json:"members"`
		} `json:"convo"`
	}
	if err := bskyChatCall(ctx, http.MethodGet, "chat.bsky.convo.getConvo?"+url.Values{"convoId": {id}}.Encode(), s.AccessJwt, nil, &conv); err != nil {
		return nil, err
	}
	names := map[string]bskyMember{}
	for _, m := range conv.Convo.Members {
		names[m.DID] = m
	}
	q := url.Values{"convoId": {id}, "limit": {strconv.Itoa(limit)}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	var page struct {
		Cursor   string            `json:"cursor"`
		Messages []bskyChatMessage `json:"messages"`
	}
	if err := bskyChatCall(ctx, http.MethodGet, "chat.bsky.convo.getMessages?"+q.Encode(), s.AccessJwt, nil, &page); err != nil {
		return nil, err
	}
	ms := &Messages{Conversation: id, Messages: []Message{}}
	for _, m := range page.Messages {
		ms.Messages = append(ms.Messages, m.message(names))
	}
	if blueskyCursor.MatchString(page.Cursor) {
		ms.NextCursor = page.Cursor
	}
	return ms, nil
}

// blueskyReply sends chat.bsky.convo.sendMessage.
// https://docs.bsky.app/docs/api/chat-bsky-convo-send-message
func blueskyReply(ctx context.Context, d *store.Channel, resolve ResolveToken, id, text string) (*Reply, error) {
	s, err := bskyLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	var res bskyChatMessage
	body := map[string]any{"convoId": id, "message": map[string]any{"text": text}}
	if err := bskyChatCall(ctx, http.MethodPost, "chat.bsky.convo.sendMessage", s.AccessJwt, body, &res); err != nil {
		return nil, err
	}
	return &Reply{Conversation: id, ID: cleanFeedText(res.ID, true), To: []string{}}, nil
}
