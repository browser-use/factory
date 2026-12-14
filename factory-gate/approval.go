package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const stepUpNeeded = "passkey_needed"

var approvalChoicePattern = regexp.MustCompile(`^[A-Za-z0-9]{1,3}$`)
var approvalSHAPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

type approvalStatement struct {
	Version  int      `json:"v"`
	Approval string   `json:"approval"`
	Card     string   `json:"card"`
	Choice   string   `json:"choice"`
	Feature  string   `json:"feature"`
	Sender   string   `json:"sender"`
	At       string   `json:"at"`
	StepUpAt string   `json:"step_up_at"`
	Key      string   `json:"key"`
	Sig      string   `json:"sig"`
	Shas     []string `json:"shas,omitempty"`
}

func (statement approvalStatement) signedBytes() []byte {
	fields := []string{"crosstalk-approval/v2", statement.Approval, statement.Card, statement.Choice,
		statement.Feature, statement.Sender, statement.At, statement.StepUpAt}
	if statement.Version == 3 {
		fields[0] = "crosstalk-approval/v3"
		fields = append(fields, strings.Join(statement.Shas, ","))
	}
	return []byte(strings.Join(fields, "\n"))
}

func (req *request) approvalAnswerCard() string {
	if req.Method != http.MethodPost {
		return ""
	}
	prefix := forwardPrefix + "approvals/"
	if req.v1() {
		prefix = v1Prefix + "cards/"
	}
	rest, ok := strings.CutPrefix(req.URL.Path, prefix)
	card, action, split := strings.Cut(rest, "/")
	if !ok || !split || action != "answer" {
		return ""
	}
	return card
}

func (req *request) approvalStepUp(now time.Time) error {
	if req.cfg.approverLogin == "" || req.actor != req.cfg.approverEmail {
		return rejection{http.StatusForbidden, "only the configured approver may do this"}
	}
	touched := req.session.value.PasskeyAt
	verified := req.verified() || (req.v1() && req.appCanAct() && req.address != "" && req.session.value.Address == req.address)
	if !verified || touched.IsZero() || now.Before(touched) || now.Sub(touched) > touchLifetime {
		return rejection{http.StatusForbidden, stepUpNeeded}
	}
	return nil
}

// approvalForAnswer returns the signed statement for an Approve or choice on a passkey card.
func (req *request) approvalForAnswer(ctx context.Context, card string, body []byte) (string, error) {
	cards, err := req.approvalCards(ctx)
	if err != nil {
		return "", err
	}
	for _, candidate := range cards {
		if candidate.ID != card {
			continue
		}
		if string(candidate.Passkey) != "true" {
			return "", nil
		}
		choice, err := approvalChoice(body)
		if err != nil || choice == "" {
			return "", err
		}
		return req.signApproval(ctx, candidate, choice)
	}
	if req.v1() {
		return "", rejection{http.StatusNotFound, "card not found"}
	}
	return "", nil
}

type approvalCard struct {
	ID      string          `json:"id"`
	Passkey json.RawMessage `json:"passkey"`
	Feature string          `json:"feature"`
	Shas    []string        `json:"shas"`
}

func validApprovalSHAs(shas []string) bool {
	if len(shas) == 0 || len(shas) > 50 {
		return false
	}
	for index, sha := range shas {
		if !approvalSHAPattern.MatchString(sha) || index > 0 && shas[index-1] >= sha {
			return false
		}
	}
	return true
}

func (req *request) approvalCards(ctx context.Context) ([]approvalCard, error) {
	lookupPath, query := "/factory/approvals", "all"
	if req.v1() {
		lookupPath, query = "/factory/v1/cards", ""
	}
	ctx, cancel := context.WithTimeout(ctx, forwardTimeout)
	defer cancel()
	target := *req.cfg.frontdeskURL
	target.Path += lookupPath
	target.RawQuery = query
	lookup, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, err
	}
	signedPath, err := canonicalTarget(lookupPath, target.RawQuery)
	if err != nil {
		return nil, err
	}
	if err := req.signForward(lookup, signedPath, nil, ""); err != nil {
		return nil, err
	}
	response, err := frontdeskClient.Do(lookup)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	unavailable := rejection{http.StatusBadGateway, "front desk unavailable"}
	if response.StatusCode != http.StatusOK {
		return nil, unavailable
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, forwardLimit+1))
	var listing struct {
		Approvals []struct {
			approvalCard
			Shas json.RawMessage `json:"shas"`
		} `json:"approvals"`
	}
	if err != nil || len(data) > forwardLimit || json.Unmarshal(data, &listing) != nil || listing.Approvals == nil {
		return nil, unavailable
	}
	cards := make([]approvalCard, 0, len(listing.Approvals))
	for _, entry := range listing.Approvals {
		card := entry.approvalCard
		passkey := string(card.Passkey)
		if card.ID == "" || (passkey != "" && passkey != "false" && passkey != "true") || (passkey == "true" && card.Feature == "") {
			return nil, unavailable
		}
		if entry.Shas != nil && (passkey != "true" || json.Unmarshal(entry.Shas, &card.Shas) != nil || !validApprovalSHAs(card.Shas)) {
			return nil, unavailable
		}
		cards = append(cards, card)
	}
	return cards, nil
}

func approvalChoice(body []byte) (string, error) {
	invalid := rejection{http.StatusBadRequest, "invalid approval choice"}
	var fields *struct {
		Kind   json.RawMessage `json:"kind"`
		Choice json.RawMessage `json:"choice"`
	}
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return "", invalid
	}
	var kind string
	_ = json.Unmarshal(fields.Kind, &kind)
	switch kind {
	case "approve":
		return "1", nil
	case "choose":
		var choice string
		if err := json.Unmarshal(fields.Choice, &choice); err != nil || !approvalChoicePattern.MatchString(choice) {
			return "", invalid
		}
		return choice, nil
	default:
		return "", nil
	}
}

func (req *request) signApproval(ctx context.Context, card approvalCard, choice string) (string, error) {
	var nonce [16]byte
	rand.Read(nonce[:])
	statement := approvalStatement{
		Version: 2, Approval: hex.EncodeToString(nonce[:]), Card: card.ID, Choice: choice, Feature: card.Feature,
		Sender: req.cfg.approverLogin, StepUpAt: req.session.value.PasskeyAt.UTC().Format(time.RFC3339),
		Key: req.signer.publicKey().ID,
	}
	if len(card.Shas) > 0 {
		statement.Version, statement.Shas = 3, card.Shas
	}
	now := req.now()
	if err := req.approvalStepUp(now); err != nil {
		return "", err
	}
	statement.At = now.UTC().Format(time.RFC3339)
	signature, err := req.signer.sign(ctx, statement.signedBytes())
	if err != nil {
		return "", rejection{http.StatusServiceUnavailable, "signing unavailable"}
	}
	statement.Sig = base64.RawURLEncoding.EncodeToString(signature)
	data, err := json.Marshal(statement)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}
