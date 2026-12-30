// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// persistDevice records the requests after login and answers them; fail
// maps a path to the status it answers with.
type persistDevice struct {
	mu       sync.Mutex
	requests []string // "METHOD path body"
	fail     map[string]int
}

func (d *persistDevice) handler(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	d.mu.Lock()
	d.requests = append(d.requests, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(body)))
	status := d.fail[r.URL.Path]
	d.mu.Unlock()
	if status != 0 {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"errorCode":` + http.StatusText(status) + `}`))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (d *persistDevice) log() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.requests)
}

func (d *persistDevice) reset() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.requests = nil
}

func newPersistClient(t *testing.T, cfg Config) (*Client, *persistDevice) {
	t.Helper()
	device := &persistDevice{fail: map[string]int{}}
	srv, _ := newTokenServer(t, device.handler)
	cfg.Host, cfg.Username, cfg.Password = srv.URL, "u", "p"
	return NewWithConfig(cfg), device
}

const (
	saveRequest     = "POST " + SaveConfigPath + " {}"
	scheduleRequest = "POST " + RebootSchedulePath + ` {"delay":10}`
	cancelRequest   = "POST " + RebootCancelPath + " {}"
	writeRequest    = `PATCH /v0/configuration/vlan/10 {"name":"x"}`
)

func write(t *testing.T, c *Client, ctx context.Context) {
	t.Helper()
	if err := c.Do(ctx, http.MethodPatch, "/v0/configuration/vlan/10", map[string]string{"name": "x"}, nil); err != nil {
		t.Fatal(err)
	}
}

func wantRequests(t *testing.T, device *persistDevice, want ...string) {
	t.Helper()
	if got := device.log(); !slices.Equal(got, want) {
		t.Fatalf("requests:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestSaveConfigOffSendsNoSave(t *testing.T) {
	c, device := newPersistClient(t, Config{})
	ctx := c.BeginChange(context.Background())
	write(t, c, ctx)
	if err := c.FinishChange(ctx); err != nil {
		t.Fatal(err)
	}
	wantRequests(t, device, writeRequest)
}

func TestSaveConfigSavesAfterAChange(t *testing.T) {
	c, device := newPersistClient(t, Config{SaveConfig: true})
	ctx := c.BeginChange(context.Background())
	write(t, c, ctx)
	if err := c.Do(ctx, http.MethodGet, "/v0/configuration/vlan/10", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.FinishChange(ctx); err != nil {
		t.Fatal(err)
	}
	// The device answers a save without a body with 400, so {} is sent.
	wantRequests(t, device, writeRequest, "GET /v0/configuration/vlan/10", saveRequest)
}

func TestSaveConfigSkipsOperationsWithoutWrites(t *testing.T) {
	c, device := newPersistClient(t, Config{SaveConfig: true, RollbackReboot: 10})
	ctx := c.BeginChange(context.Background())
	if err := c.Do(ctx, http.MethodGet, "/v0/configuration/vlan/10", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.FinishChange(ctx); err != nil {
		t.Fatal(err)
	}
	wantRequests(t, device, "GET /v0/configuration/vlan/10")
}

// Writes without a marked context, as actions send them, are not saved and
// not protected by a reboot.
func TestSaveConfigIgnoresUnmarkedWrites(t *testing.T) {
	c, device := newPersistClient(t, Config{SaveConfig: true, RollbackReboot: 10})
	write(t, c, context.Background())
	if err := c.FinishChange(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantRequests(t, device, writeRequest)
}

// The save of one operation covers what a concurrent one wrote before it.
func TestSaveConfigCoalescesSaves(t *testing.T) {
	c, device := newPersistClient(t, Config{SaveConfig: true})
	first := c.BeginChange(context.Background())
	second := c.BeginChange(context.Background())
	write(t, c, first)
	write(t, c, second)
	for _, ctx := range []context.Context{first, second} {
		if err := c.FinishChange(ctx); err != nil {
			t.Fatal(err)
		}
	}
	wantRequests(t, device, writeRequest, writeRequest, saveRequest)

	// A write after that save is saved again.
	device.reset()
	third := c.BeginChange(context.Background())
	write(t, c, third)
	if err := c.FinishChange(third); err != nil {
		t.Fatal(err)
	}
	wantRequests(t, device, writeRequest, saveRequest)
}

func TestRollbackRebootWrapsTheChange(t *testing.T) {
	c, device := newPersistClient(t, Config{SaveConfig: true, RollbackReboot: 10})
	ctx := c.BeginChange(context.Background())
	write(t, c, ctx)
	write(t, c, ctx)
	if err := c.FinishChange(ctx); err != nil {
		t.Fatal(err)
	}
	// One reboot for the operation, scheduled before its first write, and
	// cancelled only after the save.
	wantRequests(t, device, scheduleRequest, writeRequest, writeRequest, saveRequest, cancelRequest)
}

func TestRollbackRebootNeedsSaveConfig(t *testing.T) {
	c, device := newPersistClient(t, Config{RollbackReboot: 10})
	ctx := c.BeginChange(context.Background())
	write(t, c, ctx)
	if err := c.FinishChange(ctx); err != nil {
		t.Fatal(err)
	}
	wantRequests(t, device, writeRequest)
}

func TestRollbackRebootNotScheduledStopsTheWrite(t *testing.T) {
	c, device := newPersistClient(t, Config{SaveConfig: true, RollbackReboot: 10})
	device.fail[RebootSchedulePath] = http.StatusUnprocessableEntity
	ctx := c.BeginChange(context.Background())
	err := c.Do(ctx, http.MethodPatch, "/v0/configuration/vlan/10", map[string]string{"name": "x"}, nil)
	if err == nil || !strings.Contains(err.Error(), "schedule the rollback reboot, so no change was sent") {
		t.Fatalf("err = %v", err)
	}
	if err := c.FinishChange(ctx); err != nil {
		t.Fatal(err)
	}
	wantRequests(t, device, scheduleRequest)
}

func TestRollbackRebootStaysScheduledWhenTheSaveFails(t *testing.T) {
	c, device := newPersistClient(t, Config{SaveConfig: true, RollbackReboot: 10})
	start := time.Date(2026, 12, 30, 18, 18, 32, 0, time.UTC)
	c.now = func() time.Time { return start }
	ctx := c.BeginChange(context.Background())
	write(t, c, ctx)
	device.fail[SaveConfigPath] = http.StatusServiceUnavailable

	err := c.FinishChange(ctx)
	var pe *PersistError
	if !errors.As(err, &pe) {
		t.Fatalf("err = %v, want a PersistError", err)
	}
	if !pe.RebootPending || pe.Saved || !pe.RebootAt.Equal(start.Add(10*time.Minute)) {
		t.Fatalf("PersistError = %+v", pe)
	}
	// No cancel: the reboot undoes the change that may have cut off the
	// device. (retries is 0, so the save is sent once.)
	wantRequests(t, device, scheduleRequest, writeRequest, saveRequest)
}

func TestRollbackRebootCancelFailureKeepsTheSave(t *testing.T) {
	c, device := newPersistClient(t, Config{SaveConfig: true, RollbackReboot: 10})
	ctx := c.BeginChange(context.Background())
	write(t, c, ctx)
	device.fail[RebootCancelPath] = http.StatusInternalServerError

	err := c.FinishChange(ctx)
	var pe *PersistError
	if !errors.As(err, &pe) || !pe.RebootPending || !pe.Saved {
		t.Fatalf("err = %#v", err)
	}
	wantRequests(t, device, scheduleRequest, writeRequest, saveRequest, cancelRequest)
}

// A slow operation renews the reboot before half of the delay has passed, so
// the reboot cannot fall in the middle of it.
func TestRollbackRebootIsRenewedForSlowOperations(t *testing.T) {
	c, device := newPersistClient(t, Config{SaveConfig: true, RollbackReboot: 10})
	now := time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }
	ctx := c.BeginChange(context.Background())
	write(t, c, ctx)
	now = now.Add(4 * time.Minute)
	write(t, c, ctx)
	now = now.Add(2 * time.Minute) // 6 minutes after the schedule
	write(t, c, ctx)
	if err := c.FinishChange(ctx); err != nil {
		t.Fatal(err)
	}
	wantRequests(t, device,
		scheduleRequest, writeRequest, writeRequest,
		cancelRequest, scheduleRequest, writeRequest,
		saveRequest, cancelRequest)
}

// An interrupted run (cancelled context) still saves what was applied, so
// the rollback reboot does not undo a change that worked.
func TestFinishChangeIgnoresCancellation(t *testing.T) {
	c, device := newPersistClient(t, Config{SaveConfig: true, RollbackReboot: 10})
	ctx, cancel := context.WithCancel(context.Background())
	ctx = c.BeginChange(ctx)
	write(t, c, ctx)
	cancel()
	if err := c.FinishChange(ctx); err != nil {
		t.Fatal(err)
	}
	wantRequests(t, device, scheduleRequest, writeRequest, saveRequest, cancelRequest)
}

// Concurrent operations share one reboot: it is cancelled after a save that
// covers every write sent while it was scheduled, and a later write
// schedules a new one.
func TestRollbackRebootConcurrentOperations(t *testing.T) {
	c, device := newPersistClient(t, Config{SaveConfig: true, RollbackReboot: 10})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			ctx := c.BeginChange(context.Background())
			write(t, c, ctx)
			if err := c.FinishChange(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	// Every write happens while a reboot is scheduled, and the log ends with
	// a save and a cancel.
	armed := false
	requests := device.log()
	for i, request := range requests {
		switch request {
		case scheduleRequest:
			if armed {
				t.Fatalf("request %d: second schedule while one is pending:\n%s", i, strings.Join(requests, "\n"))
			}
			armed = true
		case cancelRequest:
			if !armed || requests[i-1] != saveRequest {
				t.Fatalf("request %d: cancel without a pending reboot or a save before it:\n%s", i, strings.Join(requests, "\n"))
			}
			armed = false
		case writeRequest:
			if !armed {
				t.Fatalf("request %d: write without a scheduled reboot:\n%s", i, strings.Join(requests, "\n"))
			}
		}
	}
	if armed {
		t.Fatalf("a reboot is still scheduled:\n%s", strings.Join(requests, "\n"))
	}
}
