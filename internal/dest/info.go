package dest

import (
	"context"
	"net/http"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// telegramLimit is the most characters a Telegram message holds.
const telegramLimit = 4096

// Info is what a channel's network says about its account and limits.
type Info struct {
	Account    string `json:"account"`
	TextLimit  int    `json:"text_limit"`
	Images     int    `json:"images"`      // images a post may carry; 0: kongkow lists their paths instead
	ImageBytes int    `json:"image_bytes"` // the largest image, 0 when Images is 0
	// What post publish checks before it sends: kongkow's own limits, not
	// the ones the server reports above. 0: publish checks none.
	PublishTextLimit  int `json:"publish_text_limit,omitempty"`
	PublishImages     int `json:"publish_images,omitempty"`
	PublishImageBytes int `json:"publish_image_bytes,omitempty"`
	// Threads and Instagram: the posts of the rolling window, and the
	// token as Meta describes it or as Kongkow keeps it.
	PostsToday     *Quota     `json:"posts_today,omitempty"`
	TokenExpiresAt *time.Time `json:"token_expires_at,omitempty"`
	Scopes         []string   `json:"scopes,omitempty"`
	// LinkedIn: the day's calls as Kongkow counts them, the API version it
	// sends, the most pixels of an image, and who sees the channel's posts.
	CallsToday  *Quota `json:"calls_today,omitempty"`
	APIVersion  string `json:"api_version,omitempty"`
	ImagePixels int    `json:"image_pixels,omitempty"`
	Visibility  string `json:"visibility,omitempty"`
	// Facebook: the share of the Page's call budget Meta reports used, and
	// a warning when it is high.
	Usage   *Usage `json:"usage,omitempty"`
	Warning string `json:"warning,omitempty"`
	// Instagram: the hashtags and mentions a caption may hold, the image
	// types and the aspect ratios it takes.
	Hashtags    int      `json:"hashtags,omitempty"`
	Mentions    int      `json:"mentions,omitempty"`
	ImageTypes  []string `json:"image_types,omitempty"`
	AspectRatio string   `json:"aspect_ratio,omitempty"`
}

// AccountInfo asks the network of d for its account and limits. It reads
// only and publishes nothing. A folder has no account to describe.
func AccountInfo(ctx context.Context, d *store.Channel, resolve ResolveToken) (*Info, error) {
	i, err := accountInfo(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	i.PublishTextLimit, i.PublishImages, i.PublishImageBytes = publishLimits(d.Provider)
	return i, nil
}

func accountInfo(ctx context.Context, d *store.Channel, resolve ResolveToken) (*Info, error) {
	switch d.Provider {
	case store.Telegram:
		login, err := needLogin(d, resolve, "bot token")
		if err != nil {
			return nil, err
		}
		me, err := telegramGetMe(ctx, login.Value)
		if err != nil {
			return nil, err
		}
		return &Info{Account: "@" + me, TextLimit: telegramLimit}, nil
	case store.Mastodon:
		return mastodonInfo(ctx, d, resolve)
	case store.Threads:
		return threadsInfo(ctx, d, resolve)
	case store.LinkedIn:
		return linkedinInfo(ctx, d, resolve)
	case store.Facebook:
		return facebookInfo(ctx, d, resolve)
	case store.Instagram:
		return instagramInfo(ctx, d, resolve)
	case store.Bluesky:
		s, err := bskyLogin(ctx, d, resolve)
		if err != nil {
			return nil, err
		}
		return &Info{Account: "@" + s.Handle, TextLimit: blueskyLimit, Images: maxImages, ImageBytes: blueskyImageSize}, nil
	}
	return nil, out.Errorf("a %s channel has no account to describe", d.Provider)
}

// mastodonInfo reads the account and the instance's own limits; an
// instance that does not say one keeps kongkow's.
func mastodonInfo(ctx context.Context, d *store.Channel, resolve ResolveToken) (*Info, error) {
	base, err := MastodonBase(d.Server)
	if err != nil {
		return nil, err
	}
	login, err := needLogin(d, resolve, "access token")
	if err != nil {
		return nil, err
	}
	var me struct {
		Acct string `json:"acct"`
	}
	if err := jsonCall(ctx, http.MethodGet, base+"/api/v1/accounts/verify_credentials", login.Value, nil, &me); err != nil {
		return nil, out.Errorf("mastodon: %w", err)
	}
	var inst struct {
		Configuration struct {
			Statuses struct {
				MaxCharacters    int `json:"max_characters"`
				MaxMediaAttached int `json:"max_media_attachments"`
			} `json:"statuses"`
			MediaAttachments struct {
				ImageSizeLimit int `json:"image_size_limit"`
			} `json:"media_attachments"`
		} `json:"configuration"`
	}
	if err := jsonCall(ctx, http.MethodGet, base+"/api/v2/instance", login.Value, nil, &inst); err != nil {
		return nil, out.Errorf("mastodon: %w", err)
	}
	i := &Info{Account: "@" + me.Acct, TextLimit: mastodonLimit, Images: maxImages, ImageBytes: mastodonImageSize}
	c := inst.Configuration
	if c.Statuses.MaxCharacters > 0 {
		i.TextLimit = c.Statuses.MaxCharacters
	}
	if c.Statuses.MaxMediaAttached > 0 {
		i.Images = c.Statuses.MaxMediaAttached
	}
	if c.MediaAttachments.ImageSizeLimit > 0 {
		i.ImageBytes = c.MediaAttachments.ImageSizeLimit
	}
	return i, nil
}
