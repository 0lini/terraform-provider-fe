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

// WhileDisabled runs change while IS-IS is disabled. It always enables IS-IS
// again, also after an error or when Terraform is interrupted: the switch is
// off the fabric until then. When the switch refuses to enable IS-IS with the
// changes, undo runs, if there is one, and IS-IS is enabled with the previous
// settings.
func WhileDisabled(ctx context.Context, apiClient *client.Client, change, undo func(context.Context) error) error {
	var areas []area
	if err := apiClient.Do(ctx, http.MethodGet, Path, nil, &areas); err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	enable := func() error {
		for _, entry := range areas {
			if !entry.disabled {
				continue
			}
			if err := apiClient.Do(ctx, http.MethodPatch, entry.path(), area{Type: entry.name(), State: "ON"}, nil); err != nil {
				return &DisabledError{Area: entry.name(), Err: err}
			}
		}
		return nil
	}
	var changeErr error
	for index := range areas {
		if areas[index].State != "ON" {
			continue
		}
		// Before the request: it may have been applied although it failed.
		areas[index].disabled = true
		if err := apiClient.Do(ctx, http.MethodPatch, areas[index].path(), area{Type: areas[index].name(), State: "OFF"}, nil); err != nil {
			changeErr = fmt.Errorf("disable IS-IS: %w", err)
			break
		}
	}
	if changeErr == nil {
		changeErr = change(ctx)
	}
	enableErr := enable()
	if enableErr == nil || changeErr != nil || undo == nil {
		return errors.Join(changeErr, enableErr)
	}
	// The change went through, but the switch does not start IS-IS with it.
	if undoErr := undo(ctx); undoErr != nil {
		return errors.Join(enableErr, fmt.Errorf("the previous settings could not be restored: %w", undoErr))
	}
	if err := enable(); err != nil {
		return errors.Join(enableErr, err)
	}
	var refused *DisabledError
	errors.As(enableErr, &refused)
	return fmt.Errorf("the switch refused to enable IS-IS with the new settings: %w\n\nThe previous settings were restored and IS-IS is enabled again", refused.Err)
}

// Patch sends a PATCH. When the switch refuses it because IS-IS is enabled, it
// is sent again while IS-IS is disabled. previous has the current values of
// the settings, to restore them when the switch does not enable IS-IS with the
// new ones; it may be nil. A sysAdminState in body is applied last.
func Patch(ctx context.Context, apiClient *client.Client, path string, body, previous map[string]any) error {
	err := apiClient.Do(ctx, http.MethodPatch, path, body, nil)
	if !RuntimeChangeRefused(err) {
		return err
	}
	settings, restore, state := map[string]any{}, map[string]any{}, map[string]any{}
	for name, value := range body {
		switch name {
		case "areaType":
			settings[name], restore[name], state[name] = value, value, value
		case "sysAdminState":
			state[name] = value
		default:
			settings[name] = value
			if old, found := previous[name]; found {
				restore[name] = old
			}
		}
	}
	var undo func(context.Context) error
	if len(restore) == len(settings) { // every setting has a previous value
		undo = func(ctx context.Context) error { return apiClient.Do(ctx, http.MethodPatch, path, restore, nil) }
	}
	if err := WhileDisabled(ctx, apiClient, func(ctx context.Context) error {
		return apiClient.Do(ctx, http.MethodPatch, path, settings, nil)
	}, undo); err != nil {
		return err
	}
	if _, found := state["sysAdminState"]; !found {
		return nil
	}
	return apiClient.Do(ctx, http.MethodPatch, path, state, nil)
}
