// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package isis

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"terraform-provider-fe/internal/provider/client"
)

// device is a switch with a system ID that only changes while IS-IS is
// disabled, as measured on Fabric Engine 9.4.0.0.
type device struct {
	t         *testing.T
	state     map[string]string // area => sysAdminState
	sysID     string
	refuseOn  int // number of requests to enable IS-IS that fail
	refuseIDs []string
	// refuseArea is the number of requests to enable IS-IS that fail, by area.
	refuseArea map[string]int
	// refuseOffAt is the number of the request to disable IS-IS that fails, by area.
	refuseOffAt map[string]int
	offs        map[string]int
	// refuseSysID is the number of requests to change the system ID that fail
	// although IS-IS is disabled.
	refuseSysID int
	requests    []string
}

func (d *device) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/rest/openapi")
	body, _ := io.ReadAll(r.Body)
	if r.Method != http.MethodGet {
		d.requests = append(d.requests, strings.TrimPrefix(path, Path)+" "+string(body))
	}
	w.Header().Set("Content-Type", "application/json")
	fail := func(message string) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = json.NewEncoder(w).Encode(map[string]any{"errorCode": 422, "errorMessage": message})
	}
	switch {
	case r.Method == http.MethodGet && path == "/v0/state/openapi":
		_, _ = io.WriteString(w, `{"application":"0.1.14.7"}`)
	case r.Method == http.MethodGet && path == "/v0/state/system":
		_, _ = io.WriteString(w, `{"sysName":"5520-24T-FabricEngine"}`)
	case r.Method == http.MethodGet && path == Path:
		areas := []map[string]string{}
		for _, name := range []string{"HOME", "REMOTE"} {
			if state, found := d.state[name]; found {
				areas = append(areas, map[string]string{"areaType": name, "sysAdminState": state})
			}
		}
		_ = json.NewEncoder(w).Encode(areas)
	case r.Method == http.MethodPatch && strings.HasPrefix(path, Path+"/areas/"):
		name := strings.TrimPrefix(path, Path+"/areas/")
		var settings map[string]string
		if err := json.Unmarshal(body, &settings); err != nil {
			d.t.Errorf("%s: %v", body, err)
		}
		if id, found := settings["sysId"]; found {
			for _, state := range d.state {
				if state == "ON" {
					fail("ISIS - IS-IS is enabled, runtime change not allowed.")
					return
				}
			}
			if d.refuseSysID > 0 {
				d.refuseSysID--
				fail("refused")
				return
			}
			d.sysID = id
		}
		if state, found := settings["sysAdminState"]; found {
			if state == "ON" && d.refuseArea[name] > 0 {
				d.refuseArea[name]--
				fail("refused in " + name)
				return
			}
			if state == "OFF" {
				if d.offs == nil {
					d.offs = map[string]int{}
				}
				if d.offs[name]++; d.offs[name] == d.refuseOffAt[name] {
					fail("not disabled")
					return
				}
			}
			if state == "ON" && (d.refuseOn > 0 || slices.Contains(d.refuseIDs, d.sysID)) {
				d.refuseOn--
				fail("refused")
				return
			}
			d.state[name] = state
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		d.t.Errorf("unexpected request %s %s", r.Method, path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func start(t *testing.T, d *device) *client.Client {
	t.Helper()
	d.t = t
	server := httptest.NewServer(d)
	t.Cleanup(server.Close)
	return client.NewWithConfig(client.Config{Host: server.URL + "/rest/openapi", Token: "test-token"})
}

const (
	home   = Path + "/areas/HOME"
	off    = `/areas/HOME {"areaType":"HOME","sysAdminState":"OFF"}`
	on     = `/areas/HOME {"areaType":"HOME","sysAdminState":"ON"}`
	newID  = `/areas/HOME {"areaType":"HOME","sysId":"0200.0011.0000"}`
	oldID  = `/areas/HOME {"areaType":"HOME","sysId":"0cbb.4cb8.0084"}`
	wanted = "0200.0011.0000"
)

func TestPatch(t *testing.T) {
	previous := map[string]any{"sysId": "0cbb.4cb8.0084", "sysName": "fe1"}
	for name, tc := range map[string]struct {
		device   device
		body     map[string]any
		previous map[string]any
		requests []string
		sysID    string
		state    string
		err      string
	}{
		"IS-IS disabled: one request": {
			device: device{state: map[string]string{"HOME": "OFF"}}, body: map[string]any{"areaType": "HOME", "sysId": wanted},
			requests: []string{newID}, sysID: wanted, state: "OFF",
		},
		"IS-IS enabled: disabled for the change": {
			device: device{state: map[string]string{"HOME": "ON", "REMOTE": "OFF"}}, body: map[string]any{"areaType": "HOME", "sysId": wanted}, previous: previous,
			requests: []string{newID, off, newID, on}, sysID: wanted, state: "ON",
		},
		"state in the request is applied last": {
			device: device{state: map[string]string{"HOME": "ON"}}, body: map[string]any{"areaType": "HOME", "sysId": wanted, "sysAdminState": "OFF"},
			requests: []string{`/areas/HOME {"areaType":"HOME","sysAdminState":"OFF","sysId":"0200.0011.0000"}`, off, newID, on, off},
			sysID:    wanted, state: "OFF",
		},
		"refused value is undone": {
			device: device{state: map[string]string{"HOME": "ON"}, refuseIDs: []string{wanted}}, body: map[string]any{"areaType": "HOME", "sysId": wanted}, previous: previous,
			requests: []string{newID, off, newID, on, oldID, on}, sysID: "0cbb.4cb8.0084", state: "ON", err: "previous settings were restored",
		},
		"refused value without previous one": {
			device: device{state: map[string]string{"HOME": "ON"}, refuseIDs: []string{wanted}}, body: map[string]any{"areaType": "HOME", "sysId": wanted},
			requests: []string{newID, off, newID, on}, sysID: wanted, state: "OFF", err: "IS-IS IS STILL DISABLED in the HOME area",
		},
		"IS-IS does not start at all": {
			device: device{state: map[string]string{"HOME": "ON"}, refuseOn: 2}, body: map[string]any{"areaType": "HOME", "sysId": wanted}, previous: previous,
			requests: []string{newID, off, newID, on, oldID, on}, sysID: "0cbb.4cb8.0084", state: "OFF", err: "IS-IS IS STILL DISABLED",
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := tc.device
			if d.sysID == "" {
				d.sysID = "0cbb.4cb8.0084"
			}
			err := Patch(context.Background(), start(t, &d), home, tc.body, tc.previous)
			if (err == nil) != (tc.err == "") || (err != nil && !strings.Contains(err.Error(), tc.err)) {
				t.Errorf("error %v, want %q", err, tc.err)
			}
			if !reflect.DeepEqual(d.requests, tc.requests) || d.sysID != tc.sysID || d.state["HOME"] != tc.state {
				t.Errorf("requests %q, system ID %s, IS-IS %s\nwant     %q, %s, %s", d.requests, d.sysID, d.state["HOME"], tc.requests, tc.sysID, tc.state)
			}
		})
	}
}

// TestPatchWith covers a change that is known to need IS-IS disabled, together
// with a PATCH: IS-IS is disabled once for both.
func TestPatchWith(t *testing.T) {
	previous := map[string]any{"sysId": "0cbb.4cb8.0084"}
	failed := errors.New("failed")
	for name, tc := range map[string]struct {
		device    device
		body      map[string]any
		previous  map[string]any
		firstErr  error
		undoErr   error
		requests  []string
		sysID     string
		state     string
		err       string
		wantUndos int
	}{
		"one interruption": {
			device: device{state: map[string]string{"HOME": "ON", "REMOTE": "OFF"}}, body: map[string]any{"areaType": "HOME", "sysId": wanted}, previous: previous,
			requests: []string{off, "first", newID, on}, sysID: wanted, state: "ON",
		},
		"no settings": {
			device: device{state: map[string]string{"HOME": "ON"}}, body: map[string]any{"areaType": "HOME"}, requests: []string{off, "first", on}, sysID: "0cbb.4cb8.0084", state: "ON",
		},
		"IS-IS disabled": {
			device: device{state: map[string]string{"HOME": "OFF"}}, body: map[string]any{"areaType": "HOME", "sysId": wanted}, requests: []string{"first", newID}, sysID: wanted, state: "OFF",
		},
		"state in the request is applied last": {
			device: device{state: map[string]string{"HOME": "ON"}}, body: map[string]any{"areaType": "HOME", "sysAdminState": "OFF"},
			requests: []string{off, "first", on, off}, sysID: "0cbb.4cb8.0084", state: "OFF",
		},
		"first fails: no PATCH, no undo": {
			device: device{state: map[string]string{"HOME": "ON"}}, body: map[string]any{"areaType": "HOME", "sysId": wanted}, previous: previous, firstErr: failed,
			requests: []string{off, "first", on}, sysID: "0cbb.4cb8.0084", state: "ON", err: "failed",
		},
		"refused PATCH: first is undone": {
			device: device{state: map[string]string{"HOME": "ON"}, refuseSysID: 1}, body: map[string]any{"areaType": "HOME", "sysId": wanted}, previous: previous,
			requests: []string{off, "first", newID, "undo", on}, sysID: "0cbb.4cb8.0084", state: "ON", err: "The previous settings were restored", wantUndos: 1,
		},
		"refused PATCH, undo fails": {
			device: device{state: map[string]string{"HOME": "ON"}, refuseSysID: 1}, body: map[string]any{"areaType": "HOME", "sysId": wanted}, previous: previous, undoErr: failed,
			requests: []string{off, "first", newID, "undo", on}, sysID: "0cbb.4cb8.0084", state: "ON", err: "the previous settings could not be restored: failed", wantUndos: 1,
		},
		"IS-IS does not start: both are undone, in reverse order": {
			device: device{state: map[string]string{"HOME": "ON"}, refuseIDs: []string{wanted}}, body: map[string]any{"areaType": "HOME", "sysId": wanted}, previous: previous,
			requests: []string{off, "first", newID, on, oldID, "undo", on}, sysID: "0cbb.4cb8.0084", state: "ON", err: "previous settings were restored", wantUndos: 1,
		},
		"IS-IS does not start, setting without previous value": {
			device: device{state: map[string]string{"HOME": "ON"}, refuseOn: 1}, body: map[string]any{"areaType": "HOME", "sysId": wanted},
			requests: []string{off, "first", newID, on, "undo", on}, sysID: wanted, state: "ON", err: "previous settings were restored", wantUndos: 1,
		},
		"IS-IS does not start at all": {
			device: device{state: map[string]string{"HOME": "ON"}, refuseOn: 2}, body: map[string]any{"areaType": "HOME"},
			requests: []string{off, "first", on, "undo", on}, sysID: "0cbb.4cb8.0084", state: "OFF", err: "IS-IS IS STILL DISABLED", wantUndos: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := tc.device
			d.sysID = "0cbb.4cb8.0084"
			undos := 0
			err := PatchWith(context.Background(), start(t, &d), home, tc.body, tc.previous, func(context.Context) error {
				d.requests = append(d.requests, "first")
				return tc.firstErr
			}, func(context.Context) error {
				d.requests = append(d.requests, "undo")
				undos++
				return tc.undoErr
			})
			if (err == nil) != (tc.err == "") || (err != nil && !strings.Contains(err.Error(), tc.err)) {
				t.Errorf("error %v, want %q", err, tc.err)
			}
			if !reflect.DeepEqual(d.requests, tc.requests) || d.sysID != tc.sysID || d.state["HOME"] != tc.state || undos != tc.wantUndos {
				t.Errorf("requests %q, system ID %s, IS-IS %s, %d undos\nwant     %q, %s, %s, %d", d.requests, d.sysID, d.state["HOME"], undos, tc.requests, tc.sysID, tc.state, tc.wantUndos)
			}
		})
	}
}

func TestWhileDisabled(t *testing.T) {
	failed := errors.New("failed")
	// Both areas enabled; the change fails: both are enabled again, without undo.
	d := device{state: map[string]string{"HOME": "ON", "REMOTE": "ON"}}
	err := WhileDisabled(context.Background(), start(t, &d), func(context.Context) error { return failed }, func(context.Context) error {
		t.Error("undo must not run after a failed change")
		return nil
	})
	if !errors.Is(err, failed) || d.state["HOME"] != "ON" || d.state["REMOTE"] != "ON" || len(d.requests) != 4 {
		t.Errorf("error %v, state %v, requests %q", err, d.state, d.requests)
	}
	// Interrupted by Terraform: IS-IS is still enabled again.
	d = device{state: map[string]string{"HOME": "ON"}}
	ctx, cancel := context.WithCancel(context.Background())
	apiClient := start(t, &d)
	if err := WhileDisabled(ctx, apiClient, func(context.Context) error { cancel(); return nil }, nil); err != nil || d.state["HOME"] != "ON" {
		t.Errorf("error %v, state %v", err, d.state)
	}
	var disabled *DisabledError
	d = device{state: map[string]string{"HOME": "ON"}, refuseOn: 1}
	if err := WhileDisabled(context.Background(), start(t, &d), func(context.Context) error { return nil }, nil); !errors.As(err, &disabled) || disabled.Area != "HOME" {
		t.Errorf("got %v, want a DisabledError for HOME", err)
	}
	if RuntimeChangeRefused(failed) || RuntimeChangeRefused(nil) || !RuntimeChangeRefused(&client.APIError{Message: "ISIS - IS-IS is enabled, runtime change not allowed."}) {
		t.Error("RuntimeChangeRefused is wrong")
	}
}

// TestWhileDisabledEnablesEveryArea covers a switch with two areas that does
// not enable IS-IS in one of them: every area is tried, the areas that were
// enabled are disabled again for undo, and IS-IS is enabled once more after
// undo, also after a failed one. IS-IS only stays disabled in an area when the
// switch refused the last attempt there, and the error names that area.
func TestWhileDisabledEnablesEveryArea(t *testing.T) {
	const (
		offRemote = `/areas/REMOTE {"areaType":"REMOTE","sysAdminState":"OFF"}`
		onRemote  = `/areas/REMOTE {"areaType":"REMOTE","sysAdminState":"ON"}`
	)
	failed := errors.New("failed")
	for name, tc := range map[string]struct {
		device   device
		noUndo   bool
		undoErr  error
		requests []string
		state    map[string]string
		err      []string // parts of the error
		notErr   string   // must not be in the error
		disabled []string // the areas with a DisabledError
	}{
		"second area refused: the first is disabled again for undo": {
			device:   device{refuseArea: map[string]int{"REMOTE": 1}},
			requests: []string{off, offRemote, "change", on, onRemote, off, "undo", on, onRemote},
			state:    map[string]string{"HOME": "ON", "REMOTE": "ON"}, err: []string{"REMOTE area: ", "refused in REMOTE", "previous settings were restored and IS-IS is enabled again"}, notErr: "STILL DISABLED",
		},
		"first area refused: the second is still enabled": {
			device: device{refuseArea: map[string]int{"HOME": 1}}, noUndo: true,
			requests: []string{off, offRemote, "change", on, onRemote},
			state:    map[string]string{"HOME": "OFF", "REMOTE": "ON"}, err: []string{"IS-IS IS STILL DISABLED in the HOME area"}, notErr: "REMOTE area", disabled: []string{"HOME"},
		},
		"first area refused, also after undo": {
			device:   device{refuseArea: map[string]int{"HOME": 2}},
			requests: []string{off, offRemote, "change", on, onRemote, offRemote, "undo", on, onRemote},
			state:    map[string]string{"HOME": "OFF", "REMOTE": "ON"}, err: []string{"refused to enable IS-IS with the new settings", "IS-IS IS STILL DISABLED in the HOME area"},
			notErr: "DISABLED in the REMOTE", disabled: []string{"HOME"},
		},
		"both areas refused, also after undo": {
			device:   device{refuseArea: map[string]int{"HOME": 2, "REMOTE": 2}},
			requests: []string{off, offRemote, "change", on, onRemote, "undo", on, onRemote},
			state:    map[string]string{"HOME": "OFF", "REMOTE": "OFF"}, err: []string{"IS-IS IS STILL DISABLED in the HOME area", "IS-IS IS STILL DISABLED in the REMOTE area"},
			disabled: []string{"HOME", "REMOTE"},
		},
		"failed undo: IS-IS is enabled once more": {
			device: device{refuseArea: map[string]int{"REMOTE": 1}}, undoErr: failed,
			requests: []string{off, offRemote, "change", on, onRemote, off, "undo", on, onRemote},
			state:    map[string]string{"HOME": "ON", "REMOTE": "ON"}, err: []string{"the previous settings could not be restored: failed", "refused in REMOTE"}, notErr: "STILL DISABLED",
		},
		"failed undo, and IS-IS does not start": {
			device: device{refuseArea: map[string]int{"REMOTE": 2}}, undoErr: failed,
			requests: []string{off, offRemote, "change", on, onRemote, off, "undo", on, onRemote},
			state:    map[string]string{"HOME": "ON", "REMOTE": "OFF"}, err: []string{"could not be restored: failed", "IS-IS IS STILL DISABLED in the REMOTE area"},
			notErr: "DISABLED in the HOME", disabled: []string{"REMOTE"},
		},
		"area is not disabled again: no undo, IS-IS is enabled": {
			device:   device{refuseArea: map[string]int{"REMOTE": 1}, refuseOffAt: map[string]int{"HOME": 2}},
			requests: []string{off, offRemote, "change", on, onRemote, off, on, onRemote},
			state:    map[string]string{"HOME": "ON", "REMOTE": "ON"}, err: []string{"the previous settings were not restored: disable IS-IS"}, notErr: "STILL DISABLED",
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := tc.device
			d.state = map[string]string{"HOME": "ON", "REMOTE": "ON"}
			undo := func(context.Context) error {
				d.requests = append(d.requests, "undo")
				return tc.undoErr
			}
			if tc.noUndo {
				undo = nil
			}
			err := WhileDisabled(context.Background(), start(t, &d), func(context.Context) error {
				d.requests = append(d.requests, "change")
				return nil
			}, undo)
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, part := range tc.err {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("the error does not contain %q: %v", part, err)
				}
			}
			if tc.notErr != "" && strings.Contains(err.Error(), tc.notErr) {
				t.Errorf("the error contains %q: %v", tc.notErr, err)
			}
			var disabled []string
			for _, area := range []string{"HOME", "REMOTE"} {
				if strings.Contains(err.Error(), "IS-IS IS STILL DISABLED in the "+area+" area") {
					disabled = append(disabled, area)
				}
			}
			// The areas that the error names are those that are disabled.
			for _, area := range []string{"HOME", "REMOTE"} {
				if (d.state[area] == "OFF") != slices.Contains(disabled, area) {
					t.Errorf("IS-IS is %s in the %s area, but the error names %v", d.state[area], area, disabled)
				}
			}
			if !reflect.DeepEqual(d.requests, tc.requests) || !reflect.DeepEqual(d.state, tc.state) || !reflect.DeepEqual(disabled, tc.disabled) {
				t.Errorf("requests %q, state %v, disabled %v\nwant     %q, %v, %v", d.requests, d.state, disabled, tc.requests, tc.state, tc.disabled)
			}
		})
	}
}

func TestLock(t *testing.T) {
	first, second := start(t, &device{}), start(t, &device{})
	unlock := Lock(first)
	Lock(second)() // another switch
	entered := make(chan struct{})
	go func() {
		defer Lock(first)()
		close(entered)
	}()
	select {
	case <-entered:
		t.Fatal("the lock of a switch was taken twice")
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	<-entered
}
