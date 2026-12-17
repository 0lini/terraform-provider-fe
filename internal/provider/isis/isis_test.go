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
	requests  []string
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
			d.sysID = id
		}
		if state, found := settings["sysAdminState"]; found {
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
