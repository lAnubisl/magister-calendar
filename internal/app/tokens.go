package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type Tokens struct {
	AccessToken  string  `json:"access_token"`
	RefreshToken string  `json:"refresh_token"`
	TokenType    string  `json:"token_type,omitempty"`
	Scope        string  `json:"scope,omitempty"`
	ClientID     string  `json:"client_id,omitempty"`
	ExpiresIn    int64   `json:"expires_in,omitempty"`
	ExpiresAt    float64 `json:"expires_at,omitempty"`
	AcquiredAt   string  `json:"acquired_at,omitempty"`
}

type TokenStore struct {
	Path, Endpoint, ClientID, ClientSecret string
	Client                                 *http.Client
	Now                                    func() time.Time
}

type TokenSource interface {
	Access(context.Context, bool) (string, error)
}

func loadTokens(path string) (Tokens, error) {
	var t Tokens
	b, err := os.ReadFile(path)
	if err != nil {
		return t, fmt.Errorf("read token file %s: %w", path, err)
	}
	if json.Unmarshal(b, &t) != nil {
		return t, errors.New("token file contains invalid JSON")
	}
	return t, nil
}

func (t Tokens) expiry() time.Time {
	if t.ExpiresAt > 0 {
		return time.Unix(int64(t.ExpiresAt), 0)
	}
	if acquired, err := time.Parse(time.RFC3339Nano, t.AcquiredAt); err == nil && t.ExpiresIn > 0 {
		return acquired.Add(time.Duration(t.ExpiresIn) * time.Second)
	}
	parts := strings.Split(t.AccessToken, ".")
	if len(parts) == 3 {
		if b, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil {
			var p struct {
				Exp int64 `json:"exp"`
			}
			if json.Unmarshal(b, &p) == nil && p.Exp > 0 {
				return time.Unix(p.Exp, 0)
			}
		}
	}
	return time.Time{}
}

func (s *TokenStore) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *TokenStore) Access(ctx context.Context, force bool) (string, error) {
	t, err := loadTokens(s.Path)
	if err != nil {
		return "", err
	}
	if !force && t.AccessToken != "" && t.expiry().After(s.now().Add(2*time.Minute)) {
		return t.AccessToken, nil
	}
	if t.RefreshToken == "" {
		return "", errors.New("no refresh token saved; sign in again")
	}
	clientID := s.ClientID
	if clientID == "" {
		clientID = t.ClientID
	}
	if clientID == "" {
		return "", errors.New("token file has no issuing client_id")
	}
	form := url.Values{"grant_type": {"refresh_token"}, "client_id": {clientID}, "refresh_token": {t.RefreshToken}}
	if t.Scope != "" {
		form.Set("scope", t.Scope)
	}
	if s.ClientSecret != "" {
		form.Set("client_secret", s.ClientSecret)
	}
	next, err := exchangeTokens(ctx, s.Client, s.Endpoint, form)
	if err != nil {
		return "", err
	}
	if next.RefreshToken == "" {
		next.RefreshToken = t.RefreshToken
	}
	if next.Scope == "" {
		next.Scope = t.Scope
	}
	next.ClientID = clientID
	next.AcquiredAt = s.now().UTC().Format(time.RFC3339Nano)
	next.ExpiresAt = float64(s.now().Unix() + next.ExpiresIn)
	if err = saveJSON(s.Path, next); err != nil {
		return "", fmt.Errorf("refreshed tokens could not be saved; stop and recover token file: %w", err)
	}
	return next.AccessToken, nil
}

// Token exchanges are never retried automatically: refresh tokens can rotate.
func exchangeTokens(ctx context.Context, client *http.Client, endpoint string, form url.Values) (Tokens, error) {
	var tokens Tokens
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return tokens, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return tokens, errors.New("token endpoint request failed; no automatic retry")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return tokens, err
	}
	if resp.StatusCode != 200 {
		var oauth struct {
			Error string `json:"error"`
		}
		json.Unmarshal(data, &oauth)
		if oauth.Error == "invalid_grant" {
			return tokens, errors.New("refresh/login grant expired or revoked; sign in again")
		}
		return tokens, &HTTPError{Status: resp.StatusCode, Operation: "token exchange"}
	}
	if json.Unmarshal(data, &tokens) != nil || tokens.AccessToken == "" || tokens.ExpiresIn <= 0 {
		return tokens, errors.New("token endpoint returned an incomplete response")
	}
	return tokens, nil
}

func authenticatedJSON(ctx context.Context, client *http.Client, store TokenSource, method, endpoint string, body, out any) error {
	for attempt := 0; attempt < 2; attempt++ {
		token, err := store.Access(ctx, attempt > 0)
		if err != nil {
			return err
		}
		err = jsonRequest(ctx, client, method, endpoint, token, body, out)
		var he *HTTPError
		if attempt == 0 && errors.As(err, &he) && he.Status == 401 {
			continue
		}
		return err
	}
	return errors.New("authentication retry exhausted")
}
