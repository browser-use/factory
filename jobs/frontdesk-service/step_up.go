package frontdesk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const (
	stepUpCloser      = "exe.dev"
	stepUpTimeout     = 21 * time.Second
	stepUpPostTimeout = 25 * time.Second
)

var stepUpName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

type stepUpSource struct {
	Integration string `json:"integration"`
	VM          string `json:"vm"`
}

func (s stepUpSource) valid() bool {
	return stepUpName.MatchString(s.Integration) && stepUpName.MatchString(s.VM)
}

type stepUpRunner func(context.Context, string) ([]byte, error)

func readStepUpIntegrations(ctx context.Context, vm string) ([]byte, error) {
	if reflectionURL == "" {
		return nil, errors.New("step-up integration is not configured")
	}
	if vm != localHost {
		return exec.CommandContext(ctx, "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", vm+exeVMHostSuffix, //nolint:gosec // The VM name is checked against stepUpName and the command is constant.
			"curl -sS -m 10 -- "+shellQuote(reflectionURL)).Output()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reflectionURL, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("reflection request failed")
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

func mintStepUp(ctx context.Context, source stepUpSource, run stepUpRunner) (link string, approved bool, err error) {
	if !source.valid() {
		return "", false, errors.New("invalid exe.dev step-up source")
	}
	if run == nil {
		run = readStepUpIntegrations
	}
	ctx, cancel := context.WithTimeout(ctx, stepUpTimeout)
	defer cancel()
	raw, err := run(ctx, source.VM)
	if err != nil {
		return "", false, fmt.Errorf("could not read exe.dev integrations on %s", source.VM)
	}
	var reply struct {
		Integrations []struct {
			Name     string `json:"name"`
			Approval *struct {
				Status    string `json:"status"`
				URL       string `json:"url"`
				ExpiresAt string `json:"url_expires_at"`
			} `json:"approval"`
		} `json:"integrations"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil || reply.Integrations == nil {
		return "", false, errors.New("invalid exe.dev integrations response")
	}
	for _, integration := range reply.Integrations {
		if integration.Name != source.Integration {
			continue
		}
		approval := integration.Approval
		if approval == nil || approval.Status != "needed" {
			return "", true, nil
		}
		link, err := url.Parse(approval.URL)
		if err != nil || link.Scheme != "https" || link.Host != "exe.dev" || link.User != nil {
			return "", false, errors.New("exe.dev returned an invalid approval URL")
		}
		expiresAt, err := time.Parse(time.RFC3339, approval.ExpiresAt) // a link that already lapsed is never handed out
		if err != nil || !expiresAt.After(time.Now()) {
			return "", false, errors.New("exe.dev did not return an unexpired approval URL")
		}
		return link.String(), false, nil
	}
	return "", false, fmt.Errorf("%s is not attached to %s", source.Integration, source.VM)
}

func (s *server) firstStepUp(ctx context.Context, ts string, card *cardWrite) error {
	var post map[string]json.RawMessage
	if json.Unmarshal([]byte(card.Post), &post) != nil || post["step_up_source"] == nil {
		return nil
	}
	var source stepUpSource
	var fields postLine
	if json.Unmarshal(post["step_up_source"], &source) != nil || !source.valid() ||
		json.Unmarshal([]byte(card.Post), &fields) != nil || !fields.isTodo() || !slackTS.MatchString(ts) {
		return errors.New("invalid exe.dev step-up card")
	}
	unlock := s.stepUpLocks.lock(ts)
	defer unlock()
	if _, found, err := s.cfg.store.cardPost(ctx, ts); err != nil || found {
		return err
	}
	link, approved, err := mintStepUp(ctx, source, s.stepUpRunner)
	if err != nil {
		return err
	}
	if approved {
		return fmt.Errorf("%s is already approved on %s; nothing to ask", source.Integration, source.VM)
	}
	if post["step_up"], err = json.Marshal(link); err != nil {
		return err
	}
	raw, err := json.Marshal(post)
	card.Post = string(raw)
	return err
}

func (s *server) refreshStepUp(w http.ResponseWriter, r *http.Request) {
	if !factoryCard(w, r) {
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
	var body map[string]json.RawMessage
	if err != nil || (strings.TrimSpace(string(raw)) != "" && (json.Unmarshal(raw, &body) != nil || body == nil || len(body) != 0)) {
		factoryError(w, http.StatusBadRequest, "Send an empty object or no body")
		return
	}
	ctx := r.Context()
	ts := r.PathValue("ts")
	ans := s.cfg.answers
	if ans == nil {
		factoryError(w, http.StatusServiceUnavailable, factoryUnavailable)
		return
	}
	sender, _ := factorySender(r)
	if !s.desks.mayAct(sender) || !s.mayAnswerCard(ctx, sender, ts) {
		factoryError(w, http.StatusForbidden, "This sender cannot answer")
		return
	}
	post, found, err := ans.post(ctx, ts)
	if err != nil {
		factoryError(w, http.StatusBadGateway, "Could not read the card")
		return
	}
	if !found {
		factoryError(w, http.StatusNotFound, "Approval not found")
		return
	}
	if !ans.mayAnswer(ctx, post, sender) {
		factoryError(w, http.StatusForbidden, "This sender cannot answer")
		return
	}
	if post.StepUp == "" || !post.isTodo() {
		factoryError(w, http.StatusConflict, "Not an exe.dev step-up card")
		return
	}
	if post.StepUpSource != nil {
		unlock := s.stepUpLocks.lock(ts)
		defer unlock()
		if ctx.Err() != nil {
			return
		}
	}
	if !checkOpenStepUp(w, ctx, ans, ts) {
		return
	}
	if post.StepUpSource == nil {
		factoryJSON(w, http.StatusOK, map[string]string{"url": post.StepUp})
		return
	}
	link, approved, err := mintStepUp(ctx, *post.StepUpSource, s.stepUpRunner)
	if err != nil {
		factoryJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	ctx = context.WithoutCancel(ctx)
	unlockAnswer, err := ans.lock()
	if err != nil {
		factoryError(w, http.StatusBadGateway, "Could not update the card")
		return
	}
	defer unlockAnswer()
	if !checkOpenStepUp(w, ctx, ans, ts) {
		return
	}
	if approved {
		if _, err := ans.settle(ctx, post, stepUpCloser, "", "Approved on exe.dev"); err != nil {
			factoryError(w, http.StatusBadGateway, "Could not close the card")
			return
		}
		factoryJSON(w, http.StatusOK, map[string]bool{"approved": true})
		return
	}
	if err := ans.st.saveStepUpURL(ctx, ts, link); err != nil {
		factoryError(w, http.StatusBadGateway, "Could not update the card")
		return
	}
	factoryJSON(w, http.StatusOK, map[string]string{"url": link})
}

func checkOpenStepUp(w http.ResponseWriter, ctx context.Context, ans *answers, ts string) bool {
	kind, _, err := ans.st.cardClosure(ctx, ts)
	if err != nil {
		factoryError(w, http.StatusBadGateway, "Could not read the card")
		return false
	}
	if kind != "" {
		factoryError(w, http.StatusConflict, "Already answered")
		return false
	}
	return true
}
