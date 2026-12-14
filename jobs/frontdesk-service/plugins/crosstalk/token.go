package crosstalk

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/internal/filelock"
)

func (c *Client) reloadToken(force bool) error {
	if c.path == "" {
		return nil
	}
	info, err := os.Stat(c.path)
	if err != nil || (!force && !c.mtime.IsZero() && c.mtime.Equal(info.ModTime())) {
		return err
	}
	token, err := readCrosstalkToken(c.path)
	if err != nil {
		return err
	}
	c.token, c.mtime = token, info.ModTime()
	return nil
}

func readCrosstalkToken(path string) (string, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // The token path comes from the operator home.
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(raw))
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", errors.New("crosstalk: invalid token file")
	}
	return token, nil
}

func (c *Client) pendingToken() (string, error) {
	if c.path == "" {
		return "", nil
	}
	token, err := readCrosstalkToken(c.path + ".next")
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return token, err
}

func (c *Client) do(req *http.Request) (*http.Response, []string, error) {
	c.mu.Lock()
	err := c.reloadToken(false)
	current := c.token
	pending, _ := c.pendingToken()
	c.mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	tokens := []string{current, pending}
	resp, err := c.doWithToken(req, current)
	if err != nil || resp.StatusCode != http.StatusUnauthorized || c.path == "" {
		return resp, tokens, redactCrosstalkError(err, tokens...)
	}
	unlock, err := filelock.Lock(req.Context(), c.path+".lock")
	if err != nil {
		return resp, tokens, nil
	}
	defer unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reloadToken(true) != nil {
		return resp, tokens, nil
	}
	candidate := c.token
	if candidate == current {
		candidate, _ = c.pendingToken()
	}
	if candidate == "" || candidate == current {
		return resp, tokens, nil
	}
	retry := req.Clone(req.Context())
	if req.Body != nil {
		if req.GetBody == nil {
			return resp, tokens, nil
		}
		retry.Body, err = req.GetBody()
		if err != nil {
			return resp, tokens, nil
		}
	}
	_ = resp.Body.Close()
	resp, err = c.doWithToken(retry, candidate)
	if err == nil && resp.StatusCode/100 == 2 && candidate != c.token {
		_ = c.recoverPending(candidate)
	}
	tokens = append(tokens, candidate)
	return resp, tokens, redactCrosstalkError(err, tokens...)
}

func (c *Client) doWithToken(req *http.Request, token string) (*http.Response, error) {
	req.Header.Set("Authorization", "Bearer "+token)
	return c.http.Do(req)
}

func (c *Client) recoverPending(token string) error {
	if err := c.promoteToken(token); err != nil {
		slog.Error("crosstalk: could not promote the renewed token", "error", err)
		return err
	}
	slog.Info("crosstalk: recovered the renewed token")
	return nil
}

func (c *Client) promoteToken(token string) error {
	if err := os.Rename(c.path+".next", c.path); err != nil {
		return err
	}
	c.token, c.mtime = token, time.Time{}
	return syncCrosstalkTokenDir(c.path)
}

func syncCrosstalkTokenDir(path string) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}

func (c *Client) recoverAtStartup() {
	if _, err := os.Stat(c.path + ".next"); err == nil {
		var agents AgentsState
		_ = c.get(context.Background(), "/v1/agents", &agents)
	}
}

func (c *Client) stageToken() (string, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(secret[:])
	file, err := os.CreateTemp(filepath.Dir(c.path), "."+strings.TrimSuffix(filepath.Base(c.path), ".token")+"-token-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	_, err = file.WriteString(token + "\n")
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	if err := os.Rename(file.Name(), c.path+".next"); err != nil {
		return "", err
	}
	return token, syncCrosstalkTokenDir(c.path)
}

// RenewToken rotates a file-backed token if it is at least age old.
func (c *Client) RenewToken(ctx context.Context, now time.Time, age time.Duration) error {
	if c.path == "" {
		return nil
	}
	unlock, err := filelock.Lock(ctx, c.path+".lock")
	if err != nil {
		return err
	}
	defer unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.reloadToken(true); err != nil {
		return err
	}
	if now.Sub(c.mtime) < age {
		return nil
	}
	token, err := c.pendingToken()
	if err != nil {
		return err
	}
	fresh := token == ""
	if fresh {
		token, err = c.stageToken()
		if err != nil {
			return err
		}
	} else if err := syncCrosstalkTokenDir(c.path); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	body := fmt.Sprintf(`{"token_sha256":"%x"}`, sha256.Sum256([]byte(token)))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/v1/token", strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.doWithToken(req, c.token)
	if err != nil {
		return redactCrosstalkError(err, c.token, token)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		if resp.StatusCode == http.StatusUnauthorized {
			_ = resp.Body.Close()
			probe, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/v1/agents", nil)
			if err == nil {
				verified, err := c.doWithToken(probe, token)
				if err == nil {
					_ = verified.Body.Close()
					if verified.StatusCode/100 == 2 {
						return c.recoverPending(token)
					}
				}
			}
			return StatusError{Code: resp.StatusCode}
		}
		refused := StatusError{resp.StatusCode, crosstalkErrorBody(resp.Body, c.token, token)}
		if fresh && resp.StatusCode/100 == 4 {
			if err := os.Remove(c.path + ".next"); err != nil {
				return errors.Join(refused, err)
			}
			return errors.Join(refused, syncCrosstalkTokenDir(c.path))
		}
		return refused
	}
	return c.promoteToken(token)
}
