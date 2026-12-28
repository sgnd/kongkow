package dest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Mastodon-compatible servers write account IDs in other forms than
// Mastodon's digits: Pleroma and Akkoma a base62 flake ID, GoToSocial a
// ULID. The ID can go into a path, so anything beyond letters and digits,
// or longer than 64, is refused.
func TestMastodonWhoTakesTheAccountIDFormsOfCompatibleServers(t *testing.T) {
	cases := []struct {
		id string
		ok bool
	}{
		{"109347812345678901", true},
		{"AbC9xYz12QwErT", true},
		{"01HQZ8X3K7J9V2N4M6P8R0T2W4", true},
		{strings.Repeat("a", 64), true},
		{strings.Repeat("a", 65), false},
		{"", false},
		{"12/34", false},
		{"12.34", false},
		{"12?x=1", false},
		{"12%2F", false},
		{"ab-cd", false},
	}
	for _, c := range cases {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]string{"id": c.id, "acct": "me"})
		}))
		trustTestServer(t, srv)
		me, err := mastodonWho(context.Background(), srv.URL, "tok")
		srv.Close()
		if c.ok && (err != nil || me.ID != c.id) {
			t.Errorf("id %q: %v, want it taken", c.id, err)
		}
		if !c.ok && err == nil {
			t.Errorf("id %q was taken, want it refused", c.id)
		}
	}
}
