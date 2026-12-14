package frontdesk

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	approvalPrefix            = "[crosstalk-approval] "
	dashboardApprovalRequired = "this card needs a passkey approval from the dashboard"
	approvalAnswerMismatch    = "the approval statement does not match this answer"
	approvalKeysNotSetUp      = "approval keys are not set up; passkey cards can't be answered yet"
	approveOnDashboard        = "Approve it on the dashboard."
	removePasskeyStore        = `
DROP TABLE IF EXISTS approval_passkeys;
DROP TABLE IF EXISTS approval_passkey_challenges;
`
)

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

func (p approvalStatement) signedBytes() []byte {
	fields := []string{"crosstalk-approval/v2", p.Approval, p.Card, p.Choice, p.Feature, p.Sender, p.At, p.StepUpAt}
	if p.Version == 3 {
		fields[0] = "crosstalk-approval/v3"
		fields = append(fields, strings.Join(p.Shas, ","))
	}
	return []byte(strings.Join(fields, "\n"))
}

type approvalKey struct {
	ID        string `json:"id"`
	PublicKey string `json:"public_key"`
}

func loadApprovalKeys() ([]approvalKey, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, badAnswer(approvalKeysNotSetUp)
	}
	raw, err := os.ReadFile(filepath.Join(home, ".config", "frontdesk-service", "approval-keys.json")) //nolint:gosec // The key file has a fixed path under the operator home.
	if err != nil {
		return nil, badAnswer(approvalKeysNotSetUp)
	}
	var pinned struct {
		Keys []approvalKey `json:"keys"`
	}
	if err := json.Unmarshal(raw, &pinned); err != nil || len(pinned.Keys) == 0 {
		return nil, badAnswer(approvalKeysNotSetUp)
	}
	return pinned.Keys, nil
}

func checkApprovalStatement(p approvalStatement, card postLine, choice, sender string, keys []approvalKey) error {
	if err := matchApprovalStatement(p, card, choice, sender); err != nil {
		return err
	}
	if err := checkApprovalTimes(p, time.Now()); err != nil {
		return err
	}
	for _, key := range keys {
		if key.ID != p.Key || key.ID == "" {
			continue
		}
		der, decodeErr := base64.StdEncoding.DecodeString(key.PublicKey)
		parsed, parseErr := x509.ParsePKIXPublicKey(der)
		publicKey, isEd25519 := parsed.(ed25519.PublicKey)
		sig, sigErr := base64.RawURLEncoding.DecodeString(p.Sig)
		if decodeErr == nil && parseErr == nil && isEd25519 && sigErr == nil && ed25519.Verify(publicKey, p.signedBytes(), sig) {
			return nil
		}
	}
	return badAnswer("the approval statement signature is invalid or its key is not pinned")
}

func matchApprovalStatement(p approvalStatement, card postLine, choice, sender string) error {
	validScope := p.Version == 2 && len(card.Shas) == 0 && p.Shas == nil ||
		p.Version == 3 && len(card.Shas) > 0 && slices.Equal(p.Shas, card.Shas)
	if !validScope || p.Card != card.TS || p.Choice != choice || p.Feature != card.Feature || p.Sender != sender {
		return badAnswer(approvalAnswerMismatch)
	}
	return nil
}

// checkApprovalTimes holds a statement, when its card is answered, to these clock rules: made within the last day (and not more than
// five minutes ahead), after a passkey step-up at most five minutes before it.
func checkApprovalTimes(p approvalStatement, now time.Time) error {
	at, err := time.Parse(time.RFC3339, p.At)
	if err != nil || at.After(now.Add(5*time.Minute)) || at.Before(now.Add(-24*time.Hour)) {
		return badAnswer("the approval statement is expired or not yet valid")
	}
	stepUp, err := time.Parse(time.RFC3339, p.StepUpAt)
	if err != nil || stepUp.After(at) || stepUp.Before(at.Add(-5*time.Minute)) {
		return badAnswer("the approval statement's passkey step-up is too old")
	}
	return nil
}
