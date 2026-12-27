package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

const tokenEndpoint = "https://id.jobadder.com/connect/token"

type Connection struct {
	API               string `json:"api"`
	AccessToken       string `json:"access_token"`
	RefreshToken      string `json:"refresh_token"`
	ClientID          string `json:"client_id"`
	ClientSecret      string `json:"client_secret"`
	Account           string `json:"account"`
	AccountID         string `json:"account_id,omitempty"`
	Instance          string `json:"instance,omitempty"`
	UserID            string `json:"user_id,omitempty"`
	Fingerprint       string `json:"fingerprint"`
	legacyFingerprint string
}
type Client struct {
	Config    Connection
	HTTP      *http.Client
	Save      func(Connection) error
	Wait      func(context.Context, time.Duration) error
	Pace      time.Duration
	Pacer     *pacer     // several workers at once (nil: one, at Pace)
	mu        sync.Mutex // guards Config while workers refresh the token
	LoadRetry func() (time.Time, error)
	SaveRetry func(time.Time) error
}

func secureHTTP() *http.Client {
	return &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return errors.New("redirect refused") }}
}

// patientHTTP waits longer: a page of 100 whole records can take JobAdder
// over half a minute.
func patientHTTP(base *http.Client) *http.Client {
	h := *base
	h.Timeout = 3 * time.Minute
	return &h
}
func wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// apiHost matches the regional API host JobAdder returns with a token. Its
// first label contains "api" (api, sandboxapi, ap1api, ...) and it is under
// jobadder.com, so a bearer token can only go to a JobAdder API host.
var apiHost = regexp.MustCompile(`^[a-z0-9-]*api[a-z0-9-]*(?:\.[a-z0-9-]+)*\.jobadder\.com$`)

func validateAPI(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("invalid JobAdder API address")
	}
	if u.Scheme != "https" || !apiHost.MatchString(strings.ToLower(u.Hostname())) || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Port() != "" && u.Port() != "443") || strings.TrimSuffix(u.Path, "/") != "/v2" {
		return errors.New("use the HTTPS JobAdder API address returned with your token, ending in /v2")
	}
	return nil
}
func tokenExchange(ctx context.Context, h *http.Client, endpoint string, form url.Values) (Connection, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Connection{}, errors.New("could not prepare authorization")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := h.Do(req)
	if err != nil {
		return Connection{}, errors.New("JobAdder authorization could not be reached")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return Connection{}, authorizationFailure(res.StatusCode, res.Body)
	}
	var payload struct {
		AccessToken  string          `json:"access_token"`
		RefreshToken string          `json:"refresh_token"`
		API          string          `json:"api"`
		TokenType    string          `json:"token_type"`
		Account      json.RawMessage `json:"account"`
		Instance     json.RawMessage `json:"instance"`
	}
	raw, err := readLimited(res.Body, 128<<10)
	if err != nil {
		return Connection{}, err
	}
	if json.Unmarshal(raw, &payload) != nil || payload.AccessToken == "" || !strings.EqualFold(payload.TokenType, "Bearer") {
		return Connection{}, errors.New("JobAdder returned an invalid authorization response")
	}
	if err = validateAPI(payload.API); err != nil {
		return Connection{}, err
	}
	account, err := tokenAccountID(payload.Account)
	if err != nil {
		return Connection{}, err
	}
	instance, err := tokenInstance(payload.Instance)
	if err != nil {
		return Connection{}, err
	}
	return Connection{API: strings.TrimSuffix(payload.API, "/"), AccessToken: payload.AccessToken, RefreshToken: payload.RefreshToken, AccountID: account, Instance: instance}, nil
}
func (c *Client) auth() Connection {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Config
}

// refresh gets a new access token, unless another worker already replaced
// the one that was refused.
func (c *Client) refresh(ctx context.Context, refused string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	old := c.Config
	if old.AccessToken != refused {
		return nil
	}
	if old.RefreshToken == "" || old.ClientID == "" || old.ClientSecret == "" {
		return errors.New("connection expired; reconnect JobAdder")
	}
	next, err := tokenExchange(ctx, c.HTTP, tokenEndpoint, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {old.RefreshToken}, "client_id": {old.ClientID}, "client_secret": {old.ClientSecret}})
	if err != nil {
		return err
	}
	if next.RefreshToken == "" {
		next.RefreshToken = old.RefreshToken
	}
	if (old.AccountID != "" && next.AccountID != "" && old.AccountID != next.AccountID) || (old.Instance != "" && next.Instance != "" && old.Instance != next.Instance) || old.API != next.API {
		return errors.New("refreshed connection changed source identity; reconnect using the original JobAdder account")
	}
	if next.AccountID == "" {
		next.AccountID = old.AccountID
	}
	if next.Instance == "" {
		next.Instance = old.Instance
	}
	next.UserID = old.UserID
	next.ClientID = old.ClientID
	next.ClientSecret = old.ClientSecret
	next.Account = old.Account
	next.Fingerprint = old.Fingerprint
	// Commit rotating credentials before retrying any API request.
	if c.Save != nil {
		if err = c.Save(next); err != nil {
			return errors.New("could not preserve refreshed credentials")
		}
	}
	c.Config = next
	return nil
}
func readLimited(r io.Reader, max int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, errors.New("response could not be read")
	}
	if int64(len(body)) > max {
		return nil, errors.New("response exceeded discovery size limit")
	}
	return body, nil
}

// get never follows API-supplied links and never accepts caller-supplied methods.
func (c *Client) open(ctx context.Context, path string, native bool) (*http.Response, int, error) {
	if c.LoadRetry != nil && c.Pacer == nil {
		until, err := c.LoadRetry()
		if err != nil {
			return nil, 0, errors.New("retry checkpoint could not be read")
		}
		if time.Now().Before(until) {
			return nil, 0, &CooldownError{Until: until}
		}
	}
	refreshed := false
	throttles := 0
	for attempt := 0; attempt < 4; attempt++ {
		if c.Pacer != nil {
			if err := c.Pacer.take(ctx, c.Wait); err != nil {
				return nil, 0, err
			}
		} else if c.Pace > 0 {
			if err := c.Wait(ctx, c.Pace); err != nil {
				return nil, 0, err
			}
		}
		auth := c.auth()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(auth.API, "/")+path, nil)
		if err != nil {
			return nil, 0, errors.New("invalid API request")
		}
		req.Header.Set("Authorization", "Bearer "+auth.AccessToken)
		if !native {
			req.Header.Set("Accept", "application/json")
		}
		h := c.HTTP
		if native {
			h = nativeHTTP(c.HTTP, req.URL.Host)
		}
		res, err := h.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, 0, ctx.Err()
			}
			if attempt < 3 {
				if err = c.Wait(ctx, time.Duration(1<<attempt)*time.Second); err != nil {
					return nil, 0, err
				}
				continue
			}
			if c.Pacer != nil {
				again, stop := c.Pacer.unserved()
				if stop != nil {
					return nil, 0, stop
				}
				if again {
					attempt = -1
					continue
				}
			}
			return nil, 0, errors.New("JobAdder could not be reached")
		}
		status := res.StatusCode
		if status == 401 && !refreshed {
			_ = res.Body.Close()
			refreshed = true
			if err = c.refresh(ctx, auth.AccessToken); err != nil {
				return nil, 401, err
			}
			attempt--
			continue
		}
		if status == 429 || status >= 500 {
			delay := retryDelay(res.Header.Get("Retry-After"), attempt)
			_ = res.Body.Close()
			if c.Pacer != nil {
				if status == 429 && throttles < 20 {
					throttles++
					c.Pacer.throttled(time.Now().Add(delay))
					if c.SaveRetry != nil {
						if err := c.SaveRetry(time.Now().Add(delay)); err != nil {
							return nil, status, errors.New("retry checkpoint could not be saved")
						}
					}
					attempt--
					continue
				}
				if status >= 500 && delay <= maxInlineRetry {
					if attempt < 3 {
						if err := c.Wait(ctx, delay); err != nil {
							return nil, status, err
						}
						continue
					}
					again, stop := c.Pacer.unserved()
					if stop != nil {
						return nil, status, stop
					}
					if !again {
						return nil, status, errors.New("JobAdder could not serve this; retry gaps later")
					}
					attempt = -1
					continue
				}
			}
			until := time.Now().Add(delay)
			if c.SaveRetry != nil {
				if err := c.SaveRetry(until); err != nil {
					return nil, status, errors.New("retry checkpoint could not be saved")
				}
			}
			if delay > maxInlineRetry || attempt == 3 {
				return nil, status, &CooldownError{Until: until}
			}
			if attempt < 3 {
				if err = c.Wait(ctx, delay); err != nil {
					return nil, status, err
				}
				continue
			}
			return nil, status, errors.New("JobAdder is rate-limited or temporarily unavailable; resume later")
		}
		if c.Pacer != nil {
			c.Pacer.served()
		}
		if status != 200 {
			reason := ""
			if status == 400 || status == 422 { // what JobAdder dislikes about the request itself
				reason = refusal(res.Body)
			}
			_ = res.Body.Close()
			return nil, status, errors.New("resource unavailable" + reason)
		}
		return res, status, nil
	}
	return nil, 0, errors.New("request could not complete")
}

// refusal is JobAdder's own words for refusing a request, kept short.
func refusal(body io.Reader) string {
	raw, err := io.ReadAll(io.LimitReader(body, 300))
	text := strings.Join(strings.Fields(strings.ToValidUTF8(string(raw), "")), " ")
	if err != nil || text == "" {
		return ""
	}
	return ": " + text
}

func (c *Client) get(ctx context.Context, path string) ([]byte, int, error) {
	res, status, err := c.open(ctx, path, false)
	if err != nil {
		return nil, status, err
	}
	defer res.Body.Close()
	raw, err := readLimited(res.Body, 8<<20)
	return raw, status, err
}
