// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

// Package isis makes changes that the switch only accepts while IS-IS is
// disabled: the system ID, the SPBM nickname and the MLAG peer.
package isis

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"terraform-provider-fe/internal/provider/client"
)

// Path is the endpoint of the IS-IS settings of all areas.
const Path = "/v0/configuration/spbm/isis"

// Warning and WarningDetail are the plan warning of changes that restart IS-IS.
const (
	Warning       = "The switch leaves the fabric for a moment"
	WarningDetail = "This change disables IS-IS and enables it again. Do not continue if this switch is only managed through the fabric."
)

// DisabledError reports that IS-IS could not be enabled again.
type DisabledError struct {
	Area string
	Err  error
}

func (e *DisabledError) Error() string {
	return fmt.Sprintf("IS-IS IS STILL DISABLED in the %s area, so the switch is not part of the fabric. "+
		"Enable it on the switch with \"router isis enable\": %v", e.Area, e.Err)
}

func (e *DisabledError) Unwrap() error { return e.Err }

type area struct {
	Type     string `json:"areaType,omitempty"`
	State    string `json:"sysAdminState"`
	disabled bool
}

// name is the area: switches with a single area do not report one.
func (a area) name() string {
	if a.Type == "" {
		return "HOME"
	}
	return a.Type
}

func (a area) path() string { return Path + "/areas/" + a.name() }

// RuntimeChangeRefused reports whether the switch refused a change because
// IS-IS is enabled (Fabric Engine 9.4.0.0: "ISIS - IS-IS is enabled, runtime
// change not allowed.").
func RuntimeChangeRefused(err error) bool {
	var apiError *client.APIError
	return errors.As(err, &apiError) && strings.Contains(strings.ToLower(apiError.Message+apiError.Body), "runtime change not allowed")
}

// locks has one lock for each switch, keyed by its *client.Client.
var locks sync.Map

// Lock waits until no other resource changes or reads the IS-IS settings of
// the switch, and returns the function that lets the next one in. A resource
// holds it from its first read to its last one: while IS-IS is disabled for
// one resource, another one must not read that state as the one to keep, and
// must not enable IS-IS. WhileDisabled, Patch and PatchWith need the caller to
// hold it; it is not reentrant.
func Lock(apiClient *client.Client) (unlock func()) {
	value, _ := locks.LoadOrStore(apiClient, &sync.Mutex{})
	mutex, ok := value.(*sync.Mutex)
	if !ok { // locks only holds values stored here
		return func() {}
	}
	mutex.Lock()
	return mutex.Unlock
}

// WhileDisabled runs change while IS-IS is disabled. It always enables IS-IS
// again, also after an error or when Terraform is interrupted: the switch is
// off the fabric until then. When the switch refuses to enable IS-IS with the
// changes, undo runs, if there is one, and IS-IS is enabled with the previous
// settings.
//
// It only returns with IS-IS disabled in an area that was enabled before when
// the switch refused the last attempt to enable it there; the error then has
// a DisabledError for each such area.
func WhileDisabled(ctx context.Context, apiClient *client.Client, change, undo func(context.Context) error) error {
	var areas []area
	if err := apiClient.Do(ctx, http.MethodGet, Path, nil, &areas); err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	// enable tries every area that is disabled, also after one of them failed.
	enable := func() []*DisabledError {
		var failed []*DisabledError
		for index := range areas {
			if !areas[index].disabled {
				continue
			}
			if err := apiClient.Do(ctx, http.MethodPatch, areas[index].path(), area{Type: areas[index].name(), State: "ON"}, nil); err != nil {
				failed = append(failed, &DisabledError{Area: areas[index].name(), Err: err})
				continue
			}
			areas[index].disabled = false
		}
		return failed
	}
	// disable disables every area that was enabled before and is not disabled.
	disable := func() error {
		for index := range areas {
			if areas[index].State != "ON" || areas[index].disabled {
				continue
			}
			// Before the request: it may have been applied although it failed.
			areas[index].disabled = true
			if err := apiClient.Do(ctx, http.MethodPatch, areas[index].path(), area{Type: areas[index].name(), State: "OFF"}, nil); err != nil {
				return fmt.Errorf("disable IS-IS: %w", err)
			}
		}
		return nil
	}
	changeErr := disable()
	if changeErr == nil {
		changeErr = change(ctx)
	}
	refused := enable()
	if len(refused) == 0 || changeErr != nil || undo == nil {
		return errors.Join(changeErr, join(refused))
	}
	// The change went through, but the switch does not start IS-IS with it.
	// The areas that it did enable are disabled again for undo.
	var causes []error
	for _, entry := range refused {
		causes = append(causes, fmt.Errorf("%s area: %w", entry.Area, entry.Err))
	}
	refusal := fmt.Errorf("the switch refused to enable IS-IS with the new settings: %w", errors.Join(causes...))
	var undoErr error
	if err := disable(); err != nil {
		undoErr = fmt.Errorf("the previous settings were not restored: %w", err)
	} else if err := undo(ctx); err != nil {
		undoErr = fmt.Errorf("the previous settings could not be restored: %w", err)
	}
	// Also after a failed undo: the switch may start IS-IS all the same.
	stillDisabled := enable()
	if undoErr != nil || len(stillDisabled) != 0 {
		return errors.Join(refusal, undoErr, join(stillDisabled))
	}
	return fmt.Errorf("%w\n\nThe previous settings were restored and IS-IS is enabled again", refusal)
}

func join(disabled []*DisabledError) error {
	errs := make([]error, len(disabled))
	for index, entry := range disabled {
		errs[index] = entry
	}
	return errors.Join(errs...)
}

// Patch sends a PATCH; the caller holds Lock. When the switch refuses it because IS-IS is enabled, it
// is sent again while IS-IS is disabled. previous has the current values of
// the settings, to restore them when the switch does not enable IS-IS with the
// new ones; it may be nil. A sysAdminState in body is applied last.
func Patch(ctx context.Context, apiClient *client.Client, path string, body, previous map[string]any) error {
	err := apiClient.Do(ctx, http.MethodPatch, path, body, nil)
	if !RuntimeChangeRefused(err) {
		return err
	}
	request := split(body, previous)
	var undo func(context.Context) error
	if request.restorable() {
		undo = func(ctx context.Context) error {
			return apiClient.Do(ctx, http.MethodPatch, path, request.restore, nil)
		}
	}
	if err := WhileDisabled(ctx, apiClient, func(ctx context.Context) error {
		return apiClient.Do(ctx, http.MethodPatch, path, request.settings, nil)
	}, undo); err != nil {
		return err
	}
	return request.applyState(ctx, apiClient, path)
}

// PatchWith makes a change that the switch only accepts while IS-IS is
// disabled, and sends a PATCH, with one interruption of IS-IS for both; the
// caller holds Lock. first runs, then the settings of body are sent. body may
// have no settings.
//
// first takes back what it did when it fails. undoFirst takes first back when
// the switch refuses the settings of body, or does not enable IS-IS with the
// changes; the settings of body are then restored from previous, as in Patch.
// A sysAdminState in body is applied last.
func PatchWith(ctx context.Context, apiClient *client.Client, path string, body, previous map[string]any, first, undoFirst func(context.Context) error) error {
	request := split(body, previous)
	if err := WhileDisabled(ctx, apiClient, func(ctx context.Context) error {
		if err := first(ctx); err != nil || request.changes == 0 {
			return err
		}
		err := apiClient.Do(ctx, http.MethodPatch, path, request.settings, nil)
		if err == nil {
			return nil
		}
		if undoErr := undoFirst(ctx); undoErr != nil {
			return errors.Join(err, fmt.Errorf("the previous settings could not be restored: %w", undoErr))
		}
		return fmt.Errorf("%w\n\nThe previous settings were restored", err)
	}, func(ctx context.Context) error {
		// In reverse order. Settings without a previous value stay.
		var restoreErr error
		if request.changes != 0 && request.restorable() {
			restoreErr = apiClient.Do(ctx, http.MethodPatch, path, request.restore, nil)
		}
		return errors.Join(restoreErr, undoFirst(ctx))
	}); err != nil {
		return err
	}
	return request.applyState(ctx, apiClient, path)
}

// patch is the body of a PATCH of the IS-IS settings of an area, in the parts
// that are sent one after the other.
type patch struct {
	settings map[string]any // without sysAdminState
	restore  map[string]any // the previous values of settings
	state    map[string]any // sysAdminState
	changes  int            // number of settings, without areaType
}

func split(body, previous map[string]any) patch {
	request := patch{settings: map[string]any{}, restore: map[string]any{}, state: map[string]any{}}
	for name, value := range body {
		switch name {
		case "areaType":
			request.settings[name], request.restore[name], request.state[name] = value, value, value
		case "sysAdminState":
			request.state[name] = value
		default:
			request.changes++
			request.settings[name] = value
			if old, found := previous[name]; found {
				request.restore[name] = old
			}
		}
	}
	return request
}

// restorable reports whether every setting has a previous value.
func (p patch) restorable() bool { return len(p.restore) == len(p.settings) }

func (p patch) applyState(ctx context.Context, apiClient *client.Client, path string) error {
	if _, found := p.state["sysAdminState"]; !found {
		return nil
	}
	return apiClient.Do(ctx, http.MethodPatch, path, p.state, nil)
}
