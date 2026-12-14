package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	forwardPrefix  = basePath + "/fd/"
	forwardLimit   = 25 << 20
	forwardTimeout = 60 * time.Second
)

var frontdeskClient = func() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableCompression = true
	return &http.Client{Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}()

type forwardClaims struct {
	Email    string `json:"email,omitempty"`
	SID      string `json:"sid,omitempty"`
	Admin    bool   `json:"admin"`
	Test     bool   `json:"test"`
	Preview  bool   `json:"preview,omitempty"`
	Device   bool   `json:"device,omitempty"`
	App      string `json:"app,omitempty"`
	Phone    bool   `json:"phone,omitempty"`       // a phone key; its answers carry a verified signature (phone.go)
	Voice    bool   `json:"voice,omitempty"`       // a key with an answer key (a phone's, or a Mac's that sent one): it may talk and answer
	Talk     bool   `json:"talk,omitempty"`        // a key that may run calls but holds no answer key (staging test Macs, phone.go talk): it never answers
	Name     string `json:"device_name,omitempty"` // a device key's name, for the ledger
	Approval string `json:"approval,omitempty"`
	Ended    bool   `json:"ended,omitempty"` // only the gate's own call telling Front desk a session ended (v1.go pushEnded)
	// Began is when the gate took the request, before it authenticated it: a request that began before a session ended
	// may still be signed after it (Front desk's push registration compares it with the end).
	Began  int64  `json:"began,omitempty"`
	Method string `json:"method"`
	Path   string `json:"path"`
	Body   string `json:"body"`
	Issued int64  `json:"iat"`
	Nonce  string `json:"nonce"`
	Env    string `json:"env"`
}

func canonicalTarget(path, rawQuery string) (string, error) {
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", err
	}
	if query := values.Encode(); query != "" {
		return path + "?" + query, nil
	}
	return path, nil
}

func (req *request) publicKey() error {
	if req.signer == nil {
		return rejection{http.StatusServiceUnavailable, "signing key unavailable"}
	}
	return req.respond(req.signer.publicKey())
}

func (req *request) forward(ctx context.Context, escapedSuffix string) {
	status, err := req.forwardRequest(ctx, escapedSuffix)
	if status == 0 {
		failure := rejection{http.StatusBadGateway, "front desk unavailable"}
		_ = errors.As(err, &failure)
		status = failure.status
		header := req.ResponseWriter.Header()
		header.Set("Cache-Control", "no-store")
		switch {
		case failure.reason == stepUpNeeded && req.v1():
			// apps read v1 errors as JSON {"detail"}; the same body the web's text says
			header.Set("Content-Type", "application/json")
			req.WriteHeader(status)
			_, _ = io.WriteString(req.ResponseWriter, `{"detail":"`+stepUpNeeded+`"}`+"\n")
		case failure.reason == stepUpNeeded:
			header.Set("Content-Type", "text/plain; charset=utf-8")
			header.Set("X-Content-Type-Options", "nosniff")
			req.WriteHeader(status)
			_, _ = io.WriteString(req.ResponseWriter, failure.reason)
		default:
			http.Error(req.ResponseWriter, failure.reason, status)
		}
	}
	slog.Info("front desk forward", "method", req.Method, "path", req.URL.EscapedPath(), "status", status)
}

func (req *request) forwardRequest(ctx context.Context, escapedSuffix string) (int, error) {
	if err := req.authenticate(ctx); err != nil {
		return 0, err
	}
	off := req.Method == http.MethodPost && req.URL.Path == forwardPrefix+"crosstalk/off"
	app := req.session.value.App
	switch {
	case req.v1():
		if !req.device() || (app != "read" && app != "act") && !req.phonePush() {
			return 0, rejection{http.StatusForbidden, "an app key is required"}
		}
	case app != "":
		return 0, rejection{http.StatusForbidden, "an app key can only use v1"}
	case req.device():
		if !req.deviceMay() {
			return 0, rejection{http.StatusForbidden, "a device key can't do this"}
		}
	case !req.verified() && !off:
		return 0, rejection{http.StatusUnauthorized, "passkey needed"}
	}
	switch req.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
	default:
		if !req.v1() {
			if err := req.checkOrigin(); err != nil {
				return 0, err
			}
		}
	}
	if off {
		if err := req.approvalStepUp(req.now()); err != nil {
			return 0, err
		}
	}
	if req.cfg.frontdeskURL == nil || req.signer == nil {
		return 0, rejection{http.StatusServiceUnavailable, "front desk unavailable"}
	}
	if req.ContentLength > forwardLimit {
		return 0, rejection{http.StatusRequestEntityTooLarge, "request body too large"}
	}
	body, err := io.ReadAll(http.MaxBytesReader(req.ResponseWriter, req.Body, forwardLimit))
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			return 0, rejection{http.StatusRequestEntityTooLarge, "request body too large"}
		}
		return 0, rejection{http.StatusBadRequest, "invalid request body"}
	}
	target := *req.cfg.frontdeskURL
	target.RawPath = "/factory/" + escapedSuffix
	target.Path, err = url.PathUnescape(target.RawPath)
	// The VM proxy normalises the path before the service checks the signature, so only a path it leaves as is can be signed.
	clean := path.Clean(target.Path)
	if strings.HasSuffix(target.Path, "/") {
		clean += "/" // the proxy keeps a trailing slash
	}
	if err != nil || clean != target.Path || strings.ContainsAny(target.Path, "\\?#") || !utf8.ValidString(target.Path) || !utf8.ValidString(req.URL.RawQuery) {
		return 0, rejection{http.StatusBadRequest, "invalid request path"}
	}
	target.RawQuery = req.URL.RawQuery
	target.ForceQuery = req.URL.ForceQuery
	signedPath, err := canonicalTarget(target.Path, target.RawQuery)
	if err != nil {
		return 0, rejection{http.StatusBadRequest, "invalid request query"}
	}
	if req.v1() && app == "" {
		if err := req.checkPhonePush(body); err != nil {
			return 0, err
		}
	}
	if req.talk() && req.URL.Path == forwardPrefix+"messages" {
		if err := req.checkPhoneMessage(body); err != nil {
			return 0, err
		}
	}
	if req.voice() && req.URL.Path == forwardPrefix+"voice/pending/confirm" { // carries out a card's read-back
		if err := req.verifyPhoneSignature(ctx, phoneConfirmCard, body); err != nil {
			return 0, err
		}
	}
	var approval string
	card := req.approvalAnswerCard()
	if card != "" && req.voice() {
		// a phone never carries a passkey approval: Front desk refuses it for passkey cards
		if err := req.verifyPhoneAnswer(ctx, card, body); err != nil {
			return 0, err
		}
	} else if card != "" && app != "read" {
		approval, err = req.approvalForAnswer(ctx, card, body)
		if err != nil {
			return 0, err
		}
	}
	target.Path = req.cfg.frontdeskURL.Path + target.Path
	target.RawPath = req.cfg.frontdeskURL.Path + target.RawPath
	upstreamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	upstream, err := http.NewRequestWithContext(upstreamCtx, req.Method, target.Scheme+"://"+target.Host, bytes.NewReader(body))
	if err != nil {
		return 0, rejection{http.StatusBadRequest, "invalid request target"}
	}
	upstream.URL = &target
	for _, name := range []string{"Content-Type", "Accept", "Last-Event-ID", "Range"} {
		for _, value := range req.Request.Header.Values(name) {
			upstream.Header.Add(name, value)
		}
	}
	if err := req.signForward(upstream, signedPath, body, approval); err != nil {
		return 0, err
	}
	controller := http.NewResponseController(req.ResponseWriter)
	_ = controller.SetWriteDeadline(time.Now().Add(forwardTimeout))
	timer := time.AfterFunc(forwardTimeout, cancel)
	defer timer.Stop()
	if off {
		if err := req.approvalStepUp(req.now()); err != nil {
			return 0, err
		}
	}
	response, err := frontdeskClient.Do(upstream)
	if err != nil {
		return 0, err
	}
	defer func() { _ = response.Body.Close() }()
	if mediaType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type")); mediaType == "text/event-stream" {
		timer.Stop()
		_ = controller.SetWriteDeadline(time.Time{})
	}
	header := req.ResponseWriter.Header()
	header.Set("Cache-Control", "no-store")
	for _, name := range []string{"Content-Type", "Content-Disposition", "Content-Length", "Content-Range", "Accept-Ranges", "Content-Security-Policy", "X-Content-Type-Options"} {
		if values := response.Header.Values(name); len(values) > 0 {
			header[name] = values
		}
	}
	req.WriteHeader(response.StatusCode)
	_ = controller.Flush()
	_, err = io.Copy(flushWriter{req.ResponseWriter, controller}, response.Body)
	return response.StatusCode, err
}

func (req *request) signForward(upstream *http.Request, signedPath string, body []byte, approval string) error {
	sessionHash := sha256.Sum256([]byte(req.session.value.ID))
	return req.signEnvelope(upstream, forwardClaims{
		Email: req.actor, SID: hex.EncodeToString(sessionHash[:16]), Admin: req.cfg.admins[req.actor],
		Test: req.session.value.Test, Device: req.device(), App: req.session.value.App, Phone: req.phone(), Voice: req.voice(), Talk: req.talk() && !req.voice(), Name: req.deviceLabel(), Approval: approval, Path: signedPath, Began: req.at.Unix(),
	}, body)
}

func (req *request) signEnvelope(upstream *http.Request, claims forwardClaims, body []byte) error {
	bodyHash := sha256.Sum256(body)
	nonce := make([]byte, 16)
	rand.Read(nonce)
	claims.Method = upstream.Method
	claims.Body = hex.EncodeToString(bodyHash[:])
	claims.Issued = req.now().Unix()
	claims.Nonce = base64.RawURLEncoding.EncodeToString(nonce)
	claims.Env = req.cfg.environment
	encoded, err := json.Marshal(claims)
	if err != nil {
		return err
	}
	payload := "v1." + base64.RawURLEncoding.EncodeToString(encoded)
	signature, err := req.signer.sign(upstream.Context(), []byte(payload))
	if err != nil {
		return rejection{http.StatusServiceUnavailable, "signing unavailable"}
	}
	upstream.Header.Set("X-Factory-Gate", payload+"."+base64.RawURLEncoding.EncodeToString(signature))
	if req.cfg.frontdeskToken != "" {
		upstream.Header.Set("X-Exedev-Authorization", "Bearer "+req.cfg.frontdeskToken)
	}
	return nil
}

type flushWriter struct {
	io.Writer
	controller *http.ResponseController
}

func (writer flushWriter) Write(data []byte) (int, error) {
	count, err := writer.Writer.Write(data)
	if err == nil {
		if flushErr := writer.controller.Flush(); !errors.Is(flushErr, http.ErrNotSupported) {
			err = flushErr
		}
	}
	return count, err
}
