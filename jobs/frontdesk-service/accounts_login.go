package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Adding an account to the account router from Settings › AI subscriptions. The service starts a sign-in
// on the router's admin login routes (your-org/router#10), the page shows its link (and Codex's code), and the router
// saves the account only once the sign-in finishes. Admin's word only. The router's key stays here; codes and tokens are
// never logged or kept, and only the fields the page shows pass through.

// accountLogins reaches the router's admin login routes: base is its loopback address, key gives its key for one call.
type accountLogins struct {
	base   string
	key    func(context.Context) (string, error)
	client *http.Client
}

// AccountLogin is one sign-in as the page shows it. URL and UserCode are only in the answer that starts it.
type AccountLogin struct {
	ID        string `json:"id"`
	Provider  string `json:"provider"`
	Status    string `json:"status"`
	URL       string `json:"url,omitempty"`
	UserCode  string `json:"user_code,omitempty"`
	ExpiresAt int64  `json:"expires_at"` // Unix seconds
}

var (
	loginID       = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)
	loginUserCode = regexp.MustCompile(`^[A-Za-z0-9-]{4,32}$`)
	// pending and processing wait for the person or the provider, installing for the router; install_unknown means the
	// router could not tell whether the account was saved
	loginStatuses = map[string]bool{"pending": true, "processing": true, "installing": true, "succeeded": true, "failed": true, "expired": true, "install_unknown": true}
	// the only pages a sign-in link may open: Claude's and Google's authorize pages and Codex's device page
	loginHosts = map[string]string{"claude": "claude.ai", "codex": "auth.openai.com", "google": "accounts.google.com"}
	loginPaths = map[string]string{"claude": "/oauth/authorize", "codex": "/codex/device", "google": "/o/oauth2/auth"}
	// authorize links carry the OAuth request and nothing else; Codex's device page takes no query
	loginQueryKeys = map[string]map[string]bool{
		"claude": {"client_id": true, "code": true, "code_challenge": true, "code_challenge_method": true, "redirect_uri": true, "response_type": true, "scope": true, "state": true},
		"google": {"access_type": true, "client_id": true, "code_challenge": true, "code_challenge_method": true, "prompt": true, "redirect_uri": true, "response_type": true, "scope": true, "state": true},
	}
	loginRedirects = map[string]string{"claude": "https://platform.claude.com/oauth/code/callback", "google": "https://antigravity.google/oauth-callback"}
)

// loginRefused is the router's refusal, passed on with its status: 400 a bad request, 404 no such sign-in, 409 already
// finished, 410 expired, 429 too many sign-ins at once.
type loginRefused int

func (e loginRefused) Error() string { return http.StatusText(int(e)) }

var errLoginAnswer = errors.New("account router answer unreadable")

// call sends one admin request to the router and decodes its answer into raw.
func (a accountLogins) call(ctx context.Context, method, path string, body any, raw any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	key, err := a.key(ctx)
	if err != nil {
		return err
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	// no Origin header: the router refuses any request that carries one
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := a.client
	if client == nil {
		client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("account router unreachable")
	}
	defer func() { _ = res.Body.Close() }()
	switch res.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusAccepted:
	case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict, http.StatusGone, http.StatusTooManyRequests:
		return loginRefused(res.StatusCode)
	default:
		return errors.New("account router refused the sign-in")
	}
	// one JSON object of at most 64 KiB and nothing after it
	data, err := io.ReadAll(io.LimitReader(res.Body, 64<<10+1))
	if err != nil || len(data) > 64<<10 {
		return errLoginAnswer
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(raw); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		return errLoginAnswer
	}
	return nil
}

// view is a router sign-in, refused unless it looks like one.
type view struct {
	ID        string `json:"id"`
	Provider  string `json:"provider"`
	Status    string `json:"status"`
	ExpiresAt int64  `json:"expires_at"`
	SignInURL string `json:"sign_in_url"`
	UserCode  string `json:"user_code"`
}

func (v view) login() (AccountLogin, error) {
	host, known := loginHosts[v.Provider]
	if !known || !loginID.MatchString(v.ID) || !loginStatuses[v.Status] || v.ExpiresAt <= 0 {
		return AccountLogin{}, errLoginAnswer
	}
	l := AccountLogin{ID: v.ID, Provider: v.Provider, Status: v.Status, ExpiresAt: v.ExpiresAt}
	if v.SignInURL != "" {
		u, err := url.Parse(v.SignInURL)
		if err != nil || u.Scheme != "https" || u.Host != host || u.User != nil || u.Path != loginPaths[v.Provider] || u.Fragment != "" ||
			(v.Provider == "codex" && u.RawQuery != "") {
			return AccountLogin{}, errLoginAnswer
		}
		q, err := url.ParseQuery(u.RawQuery)
		allowed := loginQueryKeys[v.Provider]
		if err != nil || q.Get("redirect_uri") != loginRedirects[v.Provider] || (v.Provider == "google" && len(q) != len(allowed)) {
			return AccountLogin{}, errLoginAnswer
		}
		for k, vals := range q {
			if !allowed[k] || len(vals) != 1 {
				return AccountLogin{}, errLoginAnswer
			}
		}
		l.URL = v.SignInURL
	}
	if v.UserCode != "" {
		if !loginUserCode.MatchString(v.UserCode) {
			return AccountLogin{}, errLoginAnswer
		}
		l.UserCode = v.UserCode
	}
	return l, nil
}

// status reads a sign-in; it never carries the link or the code.
func (a accountLogins) status(ctx context.Context, id string) (AccountLogin, error) {
	var v view
	if err := a.call(ctx, http.MethodGet, "/admin/accounts/login/"+id, nil, &v); err != nil {
		return AccountLogin{}, err
	}
	v.SignInURL, v.UserCode = "", ""
	l, err := v.login()
	if err == nil && l.ID != id {
		err = errLoginAnswer
	}
	return l, err
}

// loginBody reads a sign-in write, strictly.
func loginBody(w http.ResponseWriter, r *http.Request, into any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		fail(w, 400, "bad sign-in request")
		return false
	}
	return true
}

func loginAnswer(w http.ResponseWriter, l AccountLogin, err error) {
	// a sign-in's link and code are never cached on the way
	w.Header().Set("Cache-Control", "no-store")
	var refused loginRefused
	switch {
	case errors.As(err, &refused):
		fail(w, int(refused), map[loginRefused]string{
			400: "the account router refused the request",
			404: "no such sign-in",
			409: "this sign-in is already being finished",
			410: "this sign-in expired",
			429: "too many sign-ins at once; finish or wait for one",
		}[refused])
	case err != nil:
		fail(w, 503, "account router unavailable")
	default:
		respond(w, 200, l)
	}
}

// startLogin starts a sign-in for a new account.
func (s *server) startLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sender   string `json:"sender"`
		Provider string `json:"provider"`
	}
	if !loginBody(w, r, &body) {
		return
	}
	if body.Sender != primaryAdminLogin {
		fail(w, 403, "accounts are Admin's to add")
		return
	}
	if _, ok := loginHosts[body.Provider]; !ok {
		fail(w, 400, "provider must be claude, codex or google")
		return
	}
	if s.cfg.logins.key == nil {
		fail(w, 503, "account router unavailable")
		return
	}
	var v view
	err := s.cfg.logins.call(context.WithoutCancel(r.Context()), http.MethodPost, "/admin/accounts/login/start", map[string]string{"provider": body.Provider}, &v)
	var l AccountLogin
	if err == nil {
		l, err = v.login()
	}
	// a new sign-in waits for the person, with a link, and a code exactly when it is Codex's
	if err == nil && (l.Provider != body.Provider || l.Status != "pending" || l.URL == "" || (l.Provider == "codex") != (l.UserCode != "")) {
		err = errLoginAnswer
	}
	loginAnswer(w, l, err)
}

// loginStatus is where a sign-in stands; the page asks every few seconds while it waits.
func (s *server) loginStatus(w http.ResponseWriter, r *http.Request) {
	if who, ok := viewer(r); !ok || who != primaryAdminLogin {
		fail(w, 403, "accounts are Admin's to add")
		return
	}
	id := r.PathValue("id")
	if !loginID.MatchString(id) {
		fail(w, 404, "no such sign-in")
		return
	}
	if s.cfg.logins.key == nil {
		fail(w, 503, "account router unavailable")
		return
	}
	l, err := s.cfg.logins.status(r.Context(), id)
	loginAnswer(w, l, err)
}

// finishLogin hands the router the code the sign-in page showed. The router checks it and saves the account in the
// background; the answer is the sign-in as it then stands, and the page asks on until it ends.
func (s *server) finishLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sender string `json:"sender"`
		Code   string `json:"code"`
	}
	if !loginBody(w, r, &body) {
		return
	}
	if body.Sender != primaryAdminLogin {
		fail(w, 403, "accounts are Admin's to add")
		return
	}
	id, code := r.PathValue("id"), strings.TrimSpace(body.Code)
	if !loginID.MatchString(id) {
		fail(w, 404, "no such sign-in")
		return
	}
	if code == "" || len(code) > 2048 {
		fail(w, 400, "paste the code the sign-in page shows")
		return
	}
	if s.cfg.logins.key == nil {
		fail(w, 503, "account router unavailable")
		return
	}
	ctx := context.WithoutCancel(r.Context())
	var accepted struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := s.cfg.logins.call(ctx, http.MethodPost, "/admin/accounts/login/"+id+"/finish", map[string]string{"code": code}, &accepted); err != nil {
		loginAnswer(w, AccountLogin{}, err)
		return
	}
	if accepted.ID != id || accepted.Status != "processing" {
		loginAnswer(w, AccountLogin{}, errLoginAnswer)
		return
	}
	l, err := s.cfg.logins.status(ctx, id)
	loginAnswer(w, l, err)
}
