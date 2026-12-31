package dest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// Image limits per network: count per post and bytes per file.
const (
	maxImages         = 4
	maxAlt            = 1500 // Mastodon's limit; Bluesky allows more
	mastodonImageSize = 16 << 20
	blueskyImageSize  = 1_000_000
)

var imageTypes = map[string]bool{"image/jpeg": true, "image/png": true, "image/gif": true, "image/webp": true}

// threadsTypes are the image types Threads takes; linkedinTypes LinkedIn.
var (
	threadsTypes  = map[string]bool{"image/jpeg": true, "image/png": true}
	linkedinTypes = map[string]bool{"image/jpeg": true, "image/png": true, "image/gif": true}
)

// imageType is the type of an image by its first bytes, not its name, and
// whether it is one of imageTypes.
func imageType(data []byte) (string, bool) {
	typ := http.DetectContentType(data)
	return typ, imageTypes[typ]
}

// ImageFile is imageType for the file at path. It reads only the start.
func ImageFile(path string) (typ string, ok bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	head := make([]byte, 512) // what http.DetectContentType looks at
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", false, err
	}
	typ, ok = imageType(head[:n])
	return typ, ok, nil
}

type image struct {
	Path string
	Alt  string
	Type string
	Data []byte
}

// uploadsMedia reports whether d's network gets real image uploads.
func uploadsMedia(d *store.Channel) bool {
	return d.Provider == store.Mastodon || d.Provider == store.Bluesky || d.Provider == store.LinkedIn || d.Provider == store.Facebook
}

// takesImages reports whether d's network shows a post's images: uploaded,
// or fetched from their public address (Threads, Instagram). The others list the
// media paths in the text.
func takesImages(d *store.Channel) bool {
	return uploadsMedia(d) || d.Provider == store.Threads || d.Provider == store.Instagram
}

// CheckMedia says whether every media file of c can go to d's network,
// so nothing is uploaded or sent when one of them cannot. An Instagram
// post needs at least one image.
func CheckMedia(d *store.Channel, c Content) error {
	if d.Provider == store.Instagram && len(c.Media) == 0 {
		return out.Errorf("instagram needs at least one image")
	}
	_, err := loadImages(d, c)
	return err
}

func loadImages(d *store.Channel, c Content) ([]image, error) {
	if !takesImages(d) || len(c.Media) == 0 {
		return nil, nil
	}
	_, most, limit := publishLimits(d.Provider)
	if len(c.Media) > most {
		return nil, out.Errorf("%s takes at most %d images; this post has %d", d.Provider, most, len(c.Media))
	}
	var imgs []image
	for i, p := range c.Media {
		alt := ""
		if i < len(c.Alt) {
			alt = c.Alt[i]
		}
		most := maxAlt
		switch d.Provider {
		case store.Threads:
			most = threadsAlt
		case store.LinkedIn:
			most = linkedinAlt
		case store.Instagram:
			most = instagramAlt
		}
		if n := utf8.RuneCountInString(alt); n > most {
			return nil, out.Errorf("alt text for %s has %d characters; %s takes at most %d", p, n, d.Provider, most)
		}
		fi, err := os.Stat(p)
		if err != nil {
			return nil, out.Errorf("media %s: %w", p, err)
		}
		if !fi.Mode().IsRegular() {
			return nil, out.Errorf("media %s is not a regular file", p)
		}
		if fi.Size() > int64(limit) {
			return nil, out.Errorf("media %s is %d bytes; %s takes at most %d", p, fi.Size(), d.Provider, limit)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, out.Errorf("media %s: %w", p, err)
		}
		typ, known := imageType(data)
		if d.Provider == store.Threads && !threadsTypes[typ] {
			return nil, out.Errorf("media %s is %s; threads takes only JPEG and PNG images", p, typ)
		}
		if d.Provider == store.LinkedIn && !linkedinTypes[typ] {
			return nil, out.Errorf("media %s is %s; linkedin takes only JPEG, PNG and GIF images", p, typ)
		}
		if d.Provider == store.Instagram && !instagramTypes[typ] {
			return nil, out.Errorf("media %s is %s; instagram takes only JPEG images", p, typ)
		}
		if d.Provider == store.Facebook && !facebookTypes[typ] {
			return nil, out.Errorf("media %s is %s; Kongkow sends only JPEG, PNG and GIF images to facebook", p, typ)
		}
		if !known {
			return nil, out.Errorf("media %s is %s; only JPEG, PNG, GIF and WebP images can be uploaded", p, typ)
		}
		if d.Provider == store.Instagram {
			if err := instagramImageCheck(data); err != nil {
				return nil, out.Errorf("media %s: %w", p, err)
			}
		}
		if d.Provider == store.LinkedIn {
			if err := linkedinImageCheck(data, typ); err != nil {
				return nil, out.Errorf("media %s: %w", p, err)
			}
		}
		imgs = append(imgs, image{Path: p, Alt: alt, Type: typ, Data: data})
	}
	return imgs, nil
}

// mastodonUpload sends one image and returns its media id.
func mastodonUpload(ctx context.Context, base, tok string, img image) (string, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("file", filepath.Base(img.Path))
	if err != nil {
		return "", err
	}
	if _, err := part.Write(img.Data); err != nil {
		return "", err
	}
	if img.Alt != "" {
		if err := w.WriteField("description", img.Alt); err != nil {
			return "", err
		}
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	var res struct {
		ID string `json:"id"`
	}
	if err := rawCall(ctx, http.MethodPost, base+"/api/v2/media", tok, w.FormDataContentType(), nil, &buf, &res); err != nil {
		return "", out.Errorf("upload %s: %w", img.Path, err)
	}
	return res.ID, nil
}

// bskyUpload sends one image and returns the blob reference to embed.
func bskyUpload(ctx context.Context, jwt string, img image) (json.RawMessage, error) {
	var res struct {
		Blob json.RawMessage `json:"blob"`
	}
	if err := rawCall(ctx, http.MethodPost, bskyService+"/xrpc/com.atproto.repo.uploadBlob", jwt, img.Type, nil, bytes.NewReader(img.Data), &res); err != nil {
		return nil, out.Errorf("upload %s: %w", img.Path, err)
	}
	return res.Blob, nil
}
