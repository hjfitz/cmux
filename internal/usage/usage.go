// Package usage reads the account's rate-limit utilization — the session
// (5-hour) and weekly percentages Claude Code's /usage screen shows — from
// the same endpoint the CLI itself calls, authenticated with its stored
// OAuth token. Optional enrichment: missing credentials or a failing
// endpoint simply mean no usage meters.
package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/hjfitz/cmux/internal/paths"
)

const defaultURL = "https://api.anthropic.com/api/oauth/usage"

type Snapshot struct {
	FiveHourPct   float64
	FiveHourReset time.Time
	SevenDayPct   float64
	SevenDayReset time.Time
	FetchedAt     time.Time
}

type Fetcher struct {
	credsPath string
	url       string
	client    *http.Client
}

func NewFetcher() *Fetcher {
	url := defaultURL
	if u := os.Getenv("CMUX_USAGE_URL"); u != "" {
		url = u
	}
	return NewFetcherWith(paths.ClaudeCredentialsPath(), url)
}

func NewFetcherWith(credsPath, url string) *Fetcher {
	return &Fetcher{
		credsPath: credsPath,
		url:       url,
		client:    &http.Client{Timeout: 10 * time.Second},
	}
}

// token re-reads the credentials file every call: Claude Code rotates the
// OAuth token itself, and picking up the fresh one beats caching a dead one.
func (f *Fetcher) token() (string, error) {
	raw, err := os.ReadFile(f.credsPath)
	if err != nil {
		return "", err
	}
	var creds struct {
		ClaudeAiOauth struct {
			AccessToken string `json:"accessToken"`
		} `json:"claudeAiOauth"`
		AccessToken string `json:"accessToken"`
	}
	if err := json.Unmarshal(raw, &creds); err != nil {
		return "", err
	}
	tok := creds.ClaudeAiOauth.AccessToken
	if tok == "" {
		tok = creds.AccessToken
	}
	if tok == "" {
		return "", fmt.Errorf("no access token in %s", f.credsPath)
	}
	return tok, nil
}

func (f *Fetcher) Fetch(ctx context.Context) (Snapshot, error) {
	tok, err := f.token()
	if err != nil {
		return Snapshot{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.url, nil)
	if err != nil {
		return Snapshot{}, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")

	resp, err := f.client.Do(req)
	if err != nil {
		return Snapshot{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return Snapshot{}, fmt.Errorf("usage endpoint: HTTP %d", resp.StatusCode)
	}

	var body struct {
		FiveHour *window `json:"five_hour"`
		SevenDay *window `json:"seven_day"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return Snapshot{}, err
	}
	snap := Snapshot{FetchedAt: time.Now()}
	if body.FiveHour != nil {
		snap.FiveHourPct = body.FiveHour.Utilization
		snap.FiveHourReset = body.FiveHour.resetTime()
	}
	if body.SevenDay != nil {
		snap.SevenDayPct = body.SevenDay.Utilization
		snap.SevenDayReset = body.SevenDay.resetTime()
	}
	return snap, nil
}

type window struct {
	Utilization float64 `json:"utilization"`
	ResetsAt    string  `json:"resets_at"`
}

func (w *window) resetTime() time.Time {
	t, err := time.Parse(time.RFC3339Nano, w.ResetsAt)
	if err != nil {
		return time.Time{}
	}
	return t
}
