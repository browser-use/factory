package slack

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// botPlaceTTL is how long a conversation found unshared stays known, from the moment its lookup started: one shared
// after that is refused within it.
const botPlaceTTL = time.Minute

// botPlace is when a conversation's latest lookups started: the latest that found it unshared and the latest that refused.
type botPlace struct{ unshared, refused time.Time }

var botPlaces = struct {
	sync.Mutex
	m map[string]botPlace // by api+conversation
}{m: map[string]botPlace{}}

// botMayPost says whether the bot may post to channel (a channel, a group, a DM or a user id) through api. A lookup that
// started before a later refusal never lets the channel through.
func (c Config) botMayPost(ctx context.Context, api, channel string) error {
	key := api + channel
	start := time.Now()
	botPlaces.Lock()
	p := botPlaces.m[key]
	botPlaces.Unlock()
	if p.unshared.After(p.refused) && start.Sub(p.unshared) < botPlaceTTL {
		return nil
	}
	err := c.botPlaceUnshared(ctx, api, channel)
	botPlaces.Lock()
	defer botPlaces.Unlock()
	p = botPlaces.m[key]
	if err != nil {
		if start.After(p.refused) {
			p.refused = start
		}
	} else if start.After(p.unshared) {
		p.unshared = start
	}
	botPlaces.m[key] = p
	if err == nil && !p.unshared.After(p.refused) {
		return fmt.Errorf("%s was refused by a later lookup: %w", channel, c.SharedRefusal)
	}
	return err
}

// botPlaceUnshared looks channel up. A DM, by its user id or its D id, is allowed only to someone in the bot's own
// workspace; a DM's answer carries no sharing flags.
func (c Config) botPlaceUnshared(ctx context.Context, api, channel string) error {
	if strings.HasPrefix(channel, "U") || strings.HasPrefix(channel, "W") {
		return c.botUserInside(ctx, api, channel)
	}
	var info struct {
		Channel struct {
			Name          string `json:"name"`
			IM            bool   `json:"is_im"`
			User          string `json:"user"`
			Shared        *bool  `json:"is_shared"`
			ExtShared     *bool  `json:"is_ext_shared"`
			PendingShared *bool  `json:"is_pending_ext_shared"`
		} `json:"channel"`
	}
	if err := botRead(ctx, api, "conversations.info", url.Values{"channel": {channel}}, &info); err != nil {
		return fmt.Errorf("checking %s before posting: %w", channel, err)
	}
	place := info.Channel
	if place.IM {
		return c.botUserInside(ctx, api, place.User)
	}
	// every channel's answer has all three flags, so a missing one is unknown and refused
	if place.Shared == nil || place.ExtShared == nil || place.PendingShared == nil || *place.Shared || *place.ExtShared || *place.PendingShared {
		return fmt.Errorf("#%s (%s) is shared or its sharing is unknown: %w", place.Name, channel, c.SharedRefusal)
	}
	return nil
}

// botUserInside says whether user is a person in the bot's own workspace.
func (c Config) botUserInside(ctx context.Context, api, user string) error {
	var self struct {
		Team string `json:"team_id"`
	}
	var who struct {
		User struct {
			Team     string `json:"team_id"`
			Stranger bool   `json:"is_stranger"`
		} `json:"user"`
	}
	if err := botRead(ctx, api, "auth.test", nil, &self); err != nil {
		return fmt.Errorf("checking %s before posting: %w", user, err)
	}
	if err := botRead(ctx, api, "users.info", url.Values{"user": {user}}, &who); err != nil {
		return fmt.Errorf("checking %s before posting: %w", user, err)
	}
	if self.Team == "" || who.User.Stranger || who.User.Team != self.Team {
		return fmt.Errorf("%q is outside the workspace: %w", user, c.SharedRefusal)
	}
	return nil
}

// botRead is one Slack read as the bot.
func botRead(ctx context.Context, api, method string, params url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api+method+"?"+params.Encode(), nil)
	if err != nil {
		return err
	}
	if err := Do(req, out); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	return nil
}
