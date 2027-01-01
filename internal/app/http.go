package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

type HTTPError struct {
	Status            int
	Operation, Reason string
}

func (e *HTTPError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("%s: HTTP %d (%s)", e.Operation, e.Status, e.Reason)
	}
	return fmt.Sprintf("%s: HTTP %d", e.Operation, e.Status)
}

func newHTTPClient(timeout ...time.Duration) *http.Client {
	duration := 30 * time.Second
	if len(timeout) > 0 {
		duration = timeout[0]
	}
	return &http.Client{Timeout: duration, CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
}

func apiError(resp *http.Response, method string) *HTTPError {
	err := &HTTPError{Status: resp.StatusCode, Operation: method + " API request"}
	var detail struct {
		Error struct {
			Status string `json:"status"`
			Errors []struct {
				Reason string `json:"reason"`
			} `json:"errors"`
		} `json:"error"`
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	json.Unmarshal(b, &detail)
	allowed := map[string]bool{"rateLimitExceeded": true, "userRateLimitExceeded": true, "accessNotConfigured": true, "insufficientPermissions": true, "forbidden": true, "notFound": true, "quotaExceeded": true, "dailyLimitExceeded": true, "PERMISSION_DENIED": true, "RESOURCE_EXHAUSTED": true, "SERVICE_DISABLED": true}
	for _, item := range detail.Error.Errors {
		if allowed[item.Reason] {
			err.Reason = item.Reason
			break
		}
	}
	if err.Reason == "" && allowed[detail.Error.Status] {
		err.Reason = detail.Error.Status
	}
	return err
}

// JSON API requests are idempotent, including event inserts with stable IDs.
// Token exchanges use a separate non-retrying path to protect rotating grants.
func jsonRequest(ctx context.Context, client *http.Client, method, endpoint, token string, body, out any) error {
	var encoded []byte
	if body != nil {
		var err error
		encoded, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	policy := retryPolicy(ctx)
	for attempt := 0; attempt <= policy.MaxRetries; attempt++ {
		done, err := jsonRequestAttempt(ctx, client, method, endpoint, token, body != nil, encoded, out, attempt, policy)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
	}
	return fmt.Errorf("API retries exhausted")
}

func jsonRequestAttempt(ctx context.Context, client *http.Client, method, endpoint, token string, hasBody bool, encoded []byte, out any, attempt int, policy RetryPolicy) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "application/json")
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return retryNetworkRequest(ctx, method, attempt, policy)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return retryAPIRequest(ctx, resp, method, attempt, policy)
	}
	if out == nil || resp.StatusCode == 204 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		return true, nil
	}
	return true, decodeAPIResponse(resp, method, out)
}

func retryNetworkRequest(ctx context.Context, method string, attempt int, policy RetryPolicy) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if attempt >= policy.MaxRetries {
		return false, fmt.Errorf("%s request failed after %d attempts; check network connectivity", method, attempt+1)
	}
	if err := waitRetry(ctx, retryDelay(policy, attempt, "", time.Now())); err != nil {
		return false, err
	}
	return false, nil
}

func retryAPIRequest(ctx context.Context, resp *http.Response, method string, attempt int, policy RetryPolicy) (bool, error) {
	failure := apiError(resp, method)
	retryAfter := resp.Header.Get("Retry-After")
	status := resp.StatusCode
	resp.Body.Close()
	retriable := status == 429 || status >= 500 || failure.Reason == "rateLimitExceeded" || failure.Reason == "userRateLimitExceeded"
	if !retriable || attempt >= policy.MaxRetries {
		return false, failure
	}
	if err := waitRetry(ctx, retryDelay(policy, attempt, retryAfter, time.Now())); err != nil {
		return false, err
	}
	return false, nil
}

func decodeAPIResponse(resp *http.Response, method string, out any) error {
	const maxBody = 32 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	resp.Body.Close()
	if err != nil {
		return fmt.Errorf("read %s API response", method)
	}
	if len(data) > maxBody {
		return fmt.Errorf("%s API response exceeded 32 MiB", method)
	}
	if json.Unmarshal(data, out) != nil {
		return fmt.Errorf("%s API returned invalid JSON", method)
	}
	return nil
}
