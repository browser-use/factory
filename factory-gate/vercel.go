package main

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
)

const (
	vercelTokenHeader  = "X-Vercel-OIDC-Token"
	vercelOIDCRequired = "vercel oidc required"
	vercelClockSkew    = 30 * time.Second
	vercelKeyTTL       = 15 * time.Minute
	vercelKeyRetry     = 30 * time.Second
	vercelJWKSMaxBytes = 64 << 10
)

type vercelSettings struct {
	team, project, environment string
	teamID, projectID          string
}

func (settings vercelSettings) issuer() string { return "https://oidc.vercel.com/" + settings.team }

type vercelOIDC struct {
	settings vercelSettings
	verifier *oidc.IDTokenVerifier
	previews bool // also accept the project's Vercel preview environment (config previews)
}

func newVercelOIDC(settings vercelSettings, keys *vercelKeys) *vercelOIDC {
	return &vercelOIDC{settings: settings, verifier: oidc.NewVerifier(settings.issuer(), keys, &oidc.Config{
		ClientID: "https://vercel.com/" + settings.team, SupportedSigningAlgs: []string{oidc.RS256},
	})}
}

// valid checks a Vercel OIDC token; preview reports a token from the project's branch previews, which only a gate
// with previews accepts besides its own environment.
func (verifier *vercelOIDC) valid(ctx context.Context, raw string) (ok, preview bool) {
	if verifier == nil || raw == "" || len(raw) > 8192 {
		return false, false
	}
	token, err := verifier.verifier.Verify(ctx, raw)
	if err != nil {
		return false, false
	}
	settings := verifier.settings
	subject := "owner:" + settings.team + ":project:" + settings.project + ":environment:"
	preview = verifier.previews && settings.environment != previewEnvironment && token.Subject == subject+previewEnvironment
	now := time.Now()
	if len(token.Audience) != 1 || (token.Subject != subject+settings.environment && !preview) ||
		!token.Expiry.After(now) || token.IssuedAt.IsZero() || token.IssuedAt.After(now.Add(vercelClockSkew)) {
		return false, false
	}
	var claims struct {
		OwnerID   json.RawMessage `json:"owner_id"`
		ProjectID json.RawMessage `json:"project_id"`
	}
	ok = token.Claims(&claims) == nil && matchesVercelID(claims.OwnerID, settings.teamID) && matchesVercelID(claims.ProjectID, settings.projectID)
	return ok, ok && preview
}

func matchesVercelID(claim json.RawMessage, pin string) bool {
	if pin == "" {
		return true
	}
	var id string
	return json.Unmarshal(claim, &id) == nil && id == pin
}

type vercelKeys struct {
	url    string
	client *http.Client
	now    func() time.Time

	mu                sync.Mutex
	keys              []jose.JSONWebKey
	expires, nextLoad time.Time
}

func newVercelKeys(url string) *vercelKeys {
	return &vercelKeys{url: url, now: time.Now, client: &http.Client{
		Timeout: 3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

func (cache *vercelKeys) VerifySignature(ctx context.Context, raw string) ([]byte, error) {
	signed, err := jose.ParseSignedCompact(raw, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil {
		return nil, err
	}
	keys := cache.load(ctx, false)
	if payload := verifyVercelSignature(signed, keys); payload != nil {
		return payload, nil
	}
	if payload := verifyVercelSignature(signed, cache.load(ctx, true)); payload != nil {
		return payload, nil
	}
	return nil, errors.New("invalid Vercel signature")
}

func verifyVercelSignature(signed *jose.JSONWebSignature, keys []jose.JSONWebKey) []byte {
	kid := signed.Signatures[0].Header.KeyID
	for _, key := range keys {
		if kid == "" || key.KeyID == kid {
			if payload, err := signed.Verify(key.Key); err == nil {
				return payload
			}
		}
	}
	return nil
}

func (cache *vercelKeys) load(ctx context.Context, force bool) []jose.JSONWebKey {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	now := cache.now()
	if (force || !now.Before(cache.expires)) && !now.Before(cache.nextLoad) && ctx.Err() == nil {
		keys := cache.fetch(ctx)
		cache.nextLoad = cache.now().Add(vercelKeyRetry)
		if len(keys) != 0 {
			cache.keys, cache.expires = keys, cache.now().Add(vercelKeyTTL)
		}
	}
	if !cache.now().Before(cache.expires) {
		return nil
	}
	return cache.keys
}

func (cache *vercelKeys) fetch(ctx context.Context) []jose.JSONWebKey {
	req, err := http.NewRequestWithContext(context.WithoutCancel(ctx), http.MethodGet, cache.url, nil)
	if err != nil {
		return nil
	}
	response, err := cache.client.Do(req)
	if err != nil {
		return nil
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, vercelJWKSMaxBytes+1))
	var set jose.JSONWebKeySet
	if err != nil || len(body) > vercelJWKSMaxBytes || json.Unmarshal(body, &set) != nil {
		return nil
	}
	keys := set.Keys[:0]
	for _, key := range set.Keys {
		if _, rsaKey := key.Key.(*rsa.PublicKey); rsaKey && (key.Algorithm == "" || key.Algorithm == oidc.RS256) && (key.Use == "" || key.Use == "sig") {
			keys = append(keys, key)
		}
	}
	return keys
}
