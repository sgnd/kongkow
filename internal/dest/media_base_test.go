package dest

import (
	"net/http"
	"strings"
	"testing"
)

// The media base is shared by the networks that fetch a post's images from
// the person's own host. These pin what Threads already does before a
// second network uses the same path.

func TestMediaImageURLEscapesTheBaseName(t *testing.T) {
	for path, want := range map[string]string{
		"/tmp/launch 1.png": "https://media.example.com/k/launch%201.png",
		"/a/b/c.jpg":        "https://media.example.com/k/c.jpg",
		"/a/b/x?y#z.jpg":    "https://media.example.com/k/x%3Fy%23z.jpg",
	} {
		if got := mediaImageURL("https://media.example.com/k/", path); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
}

var jpegOnly = imageKinds{map[string]bool{"image/jpeg": true}, "a JPEG image"}

// checkImage takes the set of types the network accepts: Threads keeps
// JPEG and PNG, a JPEG-only set refuses a PNG answer.
func TestCheckImageTakesTheTypeSet(t *testing.T) {
	data := append(append([]byte(nil), pngHeader...), []byte("the picture")...)
	jpegAnswer := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(data)
	}
	s := newSite(t, map[string]http.HandlerFunc{"/png/a.jpg": pngAnswer(data), "/jpeg/a.jpg": jpegAnswer})
	useFetcher(t, s, fakeDNS{"example.com": {loopback}}, false)
	for _, c := range []struct {
		kinds imageKinds
		dir   string
		want  string
	}{
		{threadsKinds, "png", ""},
		{threadsKinds, "jpeg", ""},
		{jpegOnly, "jpeg", ""},
		{jpegOnly, "png", "not a JPEG image"},
	} {
		err := cardFetch.checkImage(t.Context(), s.base+"/"+c.dir+"/a.jpg", data, c.kinds)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s with %s: %v, want %q", c.dir, c.kinds.name, err, c.want)
		}
	}
}
