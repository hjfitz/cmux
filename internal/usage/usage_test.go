package usage

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const fixture = `{
  "five_hour": {"utilization": 46.0, "resets_at": "2026-08-19T12:20:00.203790+00:00"},
  "seven_day": {"utilization": 34.0, "resets_at": "2026-08-22T11:00:00.203811+00:00"},
  "seven_day_opus": null,
  "some_future_window": {"utilization": 5}
}`

func writeCreds(t *testing.T, token string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "creds.json")
	content := `{"claudeAiOauth":{"accessToken":"` + token + `","refreshToken":"r"}}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFetchParsesUtilization(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(fixture))
	}))
	defer srv.Close()

	f := NewFetcherWith(writeCreds(t, "tok123"), srv.URL)
	snap, err := f.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snap.FiveHourPct != 46 || snap.SevenDayPct != 34 {
		t.Fatalf("snap = %+v", snap)
	}
	if snap.FiveHourReset.IsZero() || snap.FiveHourReset.UTC().Hour() != 12 {
		t.Fatalf("five hour reset = %v", snap.FiveHourReset)
	}
}

func TestFetchMissingCredentialsFails(t *testing.T) {
	f := NewFetcherWith(filepath.Join(t.TempDir(), "absent.json"), "http://127.0.0.1:0")
	if _, err := f.Fetch(context.Background()); err == nil {
		t.Fatal("expected an error without credentials")
	}
}

func TestFetchRejectsNon200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	f := NewFetcherWith(writeCreds(t, "expired"), srv.URL)
	if _, err := f.Fetch(context.Background()); err == nil {
		t.Fatal("expected an error on 401")
	}
}

func TestFetchRereadsRotatedToken(t *testing.T) {
	var lastAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(fixture))
	}))
	defer srv.Close()

	creds := writeCreds(t, "first")
	f := NewFetcherWith(creds, srv.URL)
	if _, err := f.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(creds, []byte(`{"claudeAiOauth":{"accessToken":"second"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if lastAuth != "Bearer second" {
		t.Fatalf("rotated token not picked up, auth = %q", lastAuth)
	}
}

func TestFetchToleratesMissingWindows(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"five_hour": null, "seven_day": null}`))
	}))
	defer srv.Close()
	f := NewFetcherWith(writeCreds(t, "t"), srv.URL)
	snap, err := f.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snap.FiveHourPct != 0 || time.Since(snap.FetchedAt) > time.Minute {
		t.Fatalf("snap = %+v", snap)
	}
}
