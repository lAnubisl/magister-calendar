package app

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const sharedCalendarScope = "https://www.googleapis.com/auth/calendar.events"
const googleTokenEndpoint = "https://oauth2.googleapis.com/token"
const googleAPI = "https://www.googleapis.com/calendar/v3"

func newGoogle(c *Config, client *http.Client) (*GoogleCalendar, error) {
	source := &ServiceAccountSource{CredentialsPath: c.path(c.GoogleServiceAccount), CachePath: c.path(c.GoogleTokens), Endpoint: googleTokenEndpoint, Client: client}
	if _, err := loadServiceAccount(source.CredentialsPath); err != nil {
		return nil, err
	}
	return &GoogleCalendar{BaseURL: googleAPI, CalendarID: c.GoogleCalendarID, Client: client, Tokens: source}, nil
}

type ServiceAccountCredentials struct {
	Type       string `json:"type"`
	Email      string `json:"client_email"`
	KeyID      string `json:"private_key_id"`
	PrivateKey string `json:"private_key"`
	TokenURI   string `json:"token_uri"`
	key        *rsa.PrivateKey
}

func loadServiceAccount(path string) (*ServiceAccountCredentials, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("cannot read Google service-account JSON file")
	}
	var credentials ServiceAccountCredentials
	if json.Unmarshal(b, &credentials) != nil || credentials.Type != "service_account" || !strings.HasSuffix(credentials.Email, ".gserviceaccount.com") || !strings.Contains(credentials.Email, "@") || credentials.KeyID == "" {
		return nil, errors.New("invalid Google service-account JSON file")
	}
	if credentials.TokenURI != "" && credentials.TokenURI != googleTokenEndpoint {
		return nil, errors.New("unexpected token_uri in service-account file")
	}
	block, _ := pem.Decode([]byte(credentials.PrivateKey))
	if block == nil {
		return nil, errors.New("service-account private key is not valid PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("service-account private key is not valid PKCS8")
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok || key.N.BitLen() < 2048 {
		return nil, errors.New("service account requires an RSA key of at least 2048 bits")
	}
	if err = key.Validate(); err != nil {
		return nil, errors.New("invalid service-account RSA key")
	}
	credentials.key = key
	return &credentials, nil
}

func serviceAssertion(credentials *ServiceAccountCredentials, now time.Time, audience string) (string, error) {
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": credentials.KeyID})
	claims, _ := json.Marshal(map[string]any{"iss": credentials.Email, "scope": sharedCalendarScope, "aud": audience, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
	unsigned := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	hash := sha256.Sum256([]byte(unsigned))
	signature, err := rsa.SignPKCS1v15(rand.Reader, credentials.key, crypto.SHA256, hash[:])
	if err != nil {
		return "", errors.New("could not sign the service-account assertion")
	}
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

type ServiceAccountSource struct {
	CredentialsPath, CachePath, Endpoint string
	Client                               *http.Client
	Now                                  func() time.Time
}

func (s *ServiceAccountSource) Access(ctx context.Context, force bool) (string, error) {
	credentials, err := loadServiceAccount(s.CredentialsPath)
	if err != nil {
		return "", err
	}
	now := time.Now()
	if s.Now != nil {
		now = s.Now()
	}
	if !force {
		cached, err := loadTokens(s.CachePath)
		if err == nil && cached.AccessToken != "" && cached.ClientID == credentials.Email && cached.Scope == sharedCalendarScope && cached.expiry().After(now.Add(2*time.Minute)) {
			return cached.AccessToken, nil
		}
	}
	endpoint := s.Endpoint
	if endpoint == "" {
		endpoint = googleTokenEndpoint
	}
	assertion, err := serviceAssertion(credentials, now, endpoint)
	if err != nil {
		return "", err
	}
	tokens, err := exchangeTokens(ctx, s.Client, endpoint, url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {assertion}})
	if err != nil {
		return "", err
	}
	tokens.ClientID = credentials.Email
	tokens.Scope = sharedCalendarScope
	tokens.RefreshToken = ""
	tokens.AcquiredAt = now.UTC().Format(time.RFC3339Nano)
	tokens.ExpiresAt = float64(now.Unix() + tokens.ExpiresIn)
	if err = saveJSON(s.CachePath, tokens); err != nil {
		return "", err
	}
	return tokens.AccessToken, nil
}
