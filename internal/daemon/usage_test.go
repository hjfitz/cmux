package daemon_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hjfitz/cmux/internal/daemon"
	"github.com/hjfitz/cmux/internal/events"
	"github.com/hjfitz/cmux/internal/proto"
	"github.com/hjfitz/cmux/internal/usage"
)

func TestUsageMetersReachList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"five_hour":{"utilization":46,"resets_at":"2026-08-19T12:20:00+00:00"},"seven_day":{"utilization":34,"resets_at":"2026-08-22T11:00:00+00:00"}}`))
	}))
	defer srv.Close()
	creds := filepath.Join(t.TempDir(), "creds.json")
	if err := os.WriteFile(creds, []byte(`{"claudeAiOauth":{"accessToken":"t"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	runtimeDir := t.TempDir()
	script := filepath.Join(t.TempDir(), "fake.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := daemon.New(daemon.Options{
		RuntimeDir: runtimeDir, Version: "test", ClaudeBin: script, SessionsDir: t.TempDir(),
		UsageFetcher: usage.NewFetcherWith(creds, srv.URL),
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve() }()
	t.Cleanup(s.Shutdown)

	c := dial(t, runtimeDir)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var list proto.ListResp
		if err := c.Request(proto.TListReq, struct{}{}, proto.TListResp, &list); err != nil {
			t.Fatal(err)
		}
		if u := list.Usage; u != nil {
			if u.FiveHourPct != 46 || u.SevenDayPct != 34 {
				t.Fatalf("usage = %+v", u)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("usage meters never appeared in list")
}

func TestNoCredentialsMeansNoUsage(t *testing.T) {
	runtimeDir := t.TempDir()
	script := filepath.Join(t.TempDir(), "fake.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := daemon.New(daemon.Options{
		RuntimeDir: runtimeDir, Version: "test", ClaudeBin: script, SessionsDir: t.TempDir(),
		UsageFetcher: usage.NewFetcherWith(filepath.Join(t.TempDir(), "absent.json"), "http://127.0.0.1:0"),
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve() }()
	t.Cleanup(s.Shutdown)

	c := dial(t, runtimeDir)
	time.Sleep(300 * time.Millisecond) // give the poller its first (failing) attempt
	var list proto.ListResp
	if err := c.Request(proto.TListReq, struct{}{}, proto.TListResp, &list); err != nil {
		t.Fatal(err)
	}
	if list.Usage != nil {
		t.Fatalf("usage should be absent without credentials, got %+v", list.Usage)
	}
}

func TestUsageThresholdEventReachesSubscribers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"five_hour":{"utilization":96,"resets_at":"2026-08-19T12:20:00+00:00"},"seven_day":{"utilization":34}}`))
	}))
	defer srv.Close()
	creds := filepath.Join(t.TempDir(), "creds.json")
	if err := os.WriteFile(creds, []byte(`{"claudeAiOauth":{"accessToken":"t"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	runtimeDir := t.TempDir()
	script := filepath.Join(t.TempDir(), "fake.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := daemon.New(daemon.Options{
		RuntimeDir: runtimeDir, Version: "test", ClaudeBin: script, SessionsDir: t.TempDir(),
		UsageFetcher: usage.NewFetcherWith(creds, srv.URL),
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve() }()
	t.Cleanup(s.Shutdown)

	nc, sc := dialEvents(t, runtimeDir)
	_ = nc.SetReadDeadline(time.Now().Add(8 * time.Second))
	_, _ = fmt.Fprintln(nc, `{"v":1,"op":"subscribe"}`)

	for sc.Scan() {
		var ev events.Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Event != events.EvUsageThreshold {
			continue
		}
		var data events.UsageThresholdData
		raw, _ := json.Marshal(ev.Data)
		_ = json.Unmarshal(raw, &data)
		if data.Meter != "five_hour" || data.Threshold != 95 || data.Pct != 96 {
			t.Fatalf("threshold event = %+v", data)
		}
		return
	}
	t.Fatal("usage.threshold event never arrived")
}
