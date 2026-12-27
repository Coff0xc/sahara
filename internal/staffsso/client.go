package staffsso

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	maxFlows       = 128
	LoginWindow    = 5 * time.Minute
	ExchangeWindow = 30 * time.Second
)

type pending struct {
	state    string
	verifier string
	nonce    string
	created  time.Time
}

type ticket struct {
	account operator.Account
	expires time.Time
	created time.Time
}

type Client struct {
	settings Settings
	client   *http.Client
	oauth    oauth2.Config
	verifier *oidc.IDTokenVerifier
	mu       sync.Mutex
	pending  map[[32]byte]pending
	tickets  map[[32]byte]ticket
}

// Only the configured token and key endpoints receive back-channel traffic.
// No proxy credentials, discovery, content decoding, redirects or token reuse.
type boundedTransport struct {
	upstream    http.RoundTripper
	token, keys string
}

func (t boundedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !(req.URL.String() == t.token && req.Method == http.MethodPost || req.URL.String() == t.keys && req.Method == http.MethodGet) {
		return nil, ErrFlow
	}
	resp, err := t.upstream.RoundTrip(req)
	if err != nil {
		return nil, ErrFlow
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, ErrFlow
	}
	const limit = 512 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(raw) > limit {
		return nil, ErrFlow
	}
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	return resp, nil
}

func New(s Settings) *Client {
	transport := &http.Transport{
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: s.roots},
		MaxResponseHeaderBytes: 32 << 10, DisableCompression: true, DisableKeepAlives: true,
		MaxConnsPerHost: 4, TLSHandshakeTimeout: 4 * time.Second, ResponseHeaderTimeout: 5 * time.Second,
	}
	return newClient(s, transport)
}

func newClient(s Settings, transport http.RoundTripper) *Client {
	client := &http.Client{
		Timeout: 7 * time.Second, Transport: boundedTransport{upstream: transport, token: s.token, keys: s.keys},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	keySet := oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), client), s.keys)
	return &Client{
		settings: s, client: client,
		oauth: oauth2.Config{
			ClientID: s.ClientID, ClientSecret: s.secret,
			Endpoint:    oauth2.Endpoint{AuthURL: s.auth, TokenURL: s.token, AuthStyle: oauth2.AuthStyleInHeader},
			RedirectURL: s.Origin + CallbackPath, Scopes: []string{oidc.ScopeOpenID},
		},
		verifier: oidc.NewVerifier(s.Issuer, keySet, &oidc.Config{ClientID: s.ClientID, SupportedSigningAlgs: []string{"RS256", "ES256"}}),
		pending:  make(map[[32]byte]pending), tickets: make(map[[32]byte]ticket),
	}
}

func (c *Client) Origin() string { return c.settings.Origin }
func (c *Client) Issuer() string { return c.settings.Issuer }

func (c *Client) prune(now time.Time) {
	for k, v := range c.pending {
		if now.Before(v.created) || !now.Before(v.created.Add(LoginWindow)) {
			delete(c.pending, k)
		}
	}
	for k, v := range c.tickets {
		if now.Before(v.created) || !now.Before(v.created.Add(ExchangeWindow)) || !now.Before(v.expires) {
			delete(c.tickets, k)
		}
	}
}

func (c *Client) Begin(now time.Time) (destination, cookie string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prune(now)
	if len(c.pending) >= maxFlows {
		return "", "", ErrCapacity
	}
	item := pending{state: rand.Text() + rand.Text(), verifier: oauth2.GenerateVerifier(), nonce: rand.Text() + rand.Text(), created: now}
	cookie = rand.Text() + rand.Text()
	c.pending[sha256.Sum256([]byte(cookie))] = item
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(item.verifier), oidc.Nonce(item.nonce), oauth2.SetAuthURLParam("max_age", "3600")}
	if c.settings.acr != "" {
		opts = append(opts, oauth2.SetAuthURLParam("acr_values", c.settings.acr))
	}
	return c.oauth.AuthCodeURL(item.state, opts...), cookie, nil
}

func (c *Client) consume(cookie, state string, now time.Time) (pending, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prune(now)
	key := sha256.Sum256([]byte(cookie))
	item, ok := c.pending[key]
	if !ok || state != item.state {
		return pending{}, false
	}
	delete(c.pending, key)
	return item, true
}

func (c *Client) Verify(ctx context.Context, cookie, state, code string) (operator.Identity, time.Time, error) {
	failure := func() (operator.Identity, time.Time, error) { return operator.Identity{}, time.Time{}, ErrFlow }
	item, ok := c.consume(cookie, state, time.Now())
	if !ok || !asciiValue(code, 4096) {
		return failure()
	}
	ctx, cancel := context.WithTimeout(oidc.ClientContext(ctx, c.client), 12*time.Second)
	defer cancel()
	token, err := c.oauth.Exchange(ctx, code, oauth2.VerifierOption(item.verifier))
	if err != nil {
		return failure()
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok || len(raw) > 64<<10 {
		return failure()
	}
	id, err := c.verifier.Verify(ctx, raw)
	now := time.Now()
	if err != nil || id.Issuer != c.settings.Issuer || len(id.Audience) != 1 || id.Audience[0] != c.settings.ClientID ||
		!asciiValue(id.Subject, 255) || id.Nonce != item.nonce || !id.Expiry.After(now) || id.IssuedAt.After(now.Add(60*time.Second)) ||
		id.IssuedAt.Before(item.created.Add(-60*time.Second)) || !id.IssuedAt.Before(id.Expiry) {
		return failure()
	}
	if id.AccessTokenHash != "" && id.VerifyAccessToken(token.AccessToken) != nil {
		return failure()
	}
	var assurance struct {
		Party    string   `json:"azp"`
		Methods  []string `json:"amr"`
		Context  string   `json:"acr"`
		AuthTime int64    `json:"auth_time"`
	}
	if id.Claims(&assurance) != nil || assurance.Party != "" && assurance.Party != c.settings.ClientID ||
		c.settings.amr && !slices.Contains(assurance.Methods, "mfa") ||
		c.settings.acr != "" && assurance.Context != c.settings.acr ||
		assurance.AuthTime > now.Unix()+60 || assurance.AuthTime <= now.Unix()-3600 ||
		assurance.AuthTime > id.IssuedAt.Unix()+60 {
		return failure()
	}
	end := id.Expiry
	if cap := time.Unix(assurance.AuthTime, 0).Add(time.Hour); cap.Before(end) {
		end = cap
	}
	return operator.Identity{Issuer: id.Issuer, ClientID: c.settings.ClientID, Subject: id.Subject}, end, nil
}

// A callback only issues an opaque one-use ticket. The actual local session
// is created via a same-origin POST and is never put in a URL or cookie.
func (c *Client) Ticket(a operator.Account, until, now time.Time) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prune(now)
	if a.Login != operator.OIDC || !until.After(now) {
		return "", ErrFlow
	}
	if len(c.tickets) >= maxFlows {
		return "", ErrCapacity
	}
	raw := rand.Text() + rand.Text()
	c.tickets[sha256.Sum256([]byte(raw))] = ticket{account: a, expires: until, created: now}
	return raw, nil
}

func (c *Client) Redeem(raw string, now time.Time) (operator.Account, time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prune(now)
	key := sha256.Sum256([]byte(raw))
	value, ok := c.tickets[key]
	if !ok {
		return operator.Account{}, time.Time{}, ErrFlow
	}
	delete(c.tickets, key)
	return value.account, value.expires, nil
}
