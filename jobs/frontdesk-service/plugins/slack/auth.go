package slack

import (
	"net/http"
	"strings"
	"sync"
)

// tokens maps an API root to the bot token its calls carry. An exe.dev-style integration root adds
// auth itself and is never listed; an install's own Slack app (factory.config) is.
var tokens sync.Map

// UseToken makes every call under the API root carry token. Call it once at start, before any call.
func UseToken(api, token string) { tokens.Store(api, token) }

func authorize(req *http.Request) {
	if req.Header == nil {
		req.Header = http.Header{}
	}
	tokens.Range(func(api, token any) bool {
		if req.Header.Get("Authorization") == "" && strings.HasPrefix(req.URL.String(), api.(string)) { // a caller's own credentials stay
			req.Header.Set("Authorization", "Bearer "+token.(string))
			return false
		}
		return true
	})
}
