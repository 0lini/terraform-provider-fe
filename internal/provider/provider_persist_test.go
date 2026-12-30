// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"terraform-provider-fe/internal/provider/persist"
)

// TestWrapKeepsInterfaces checks that every resource is wrapped by
// persist.Wrap and that the wrapper loses nothing: a resource that implements
// an optional interface the wrapper does not pass on would silently lose it.
func TestWrapKeepsInterfaces(t *testing.T) {
	for _, newResource := range (&fabricEngineProvider{}).Resources(context.Background()) {
		wrapped := newResource()
		inner := persist.Unwrap(wrapped)
		if inner == wrapped {
			t.Errorf("%T is not wrapped by persist.Wrap", wrapped)
			continue
		}
		for name, implements := range map[string]bool{
			"ConfigValidators": implementsAny[resource.ResourceWithConfigValidators](inner),
			"UpgradeState":     implementsAny[resource.ResourceWithUpgradeState](inner),
			"MoveState":        implementsAny[resource.ResourceWithMoveState](inner),
			"Identity":         implementsAny[resource.ResourceWithIdentity](inner),
			"UpgradeIdentity":  implementsAny[resource.ResourceWithUpgradeIdentity](inner),
		} {
			if implements {
				t.Errorf("%T implements ResourceWith%s, which persist.Wrap does not pass on; add it to the wrapper", inner, name)
			}
		}
		// The wrapper answers an import itself only for a resource without
		// one; every resource here has one.
		if !implementsAny[resource.ResourceWithImportState](inner) {
			t.Errorf("%T has no ImportState; the wrapper reports it as not implemented", inner)
		}
	}
}

func implementsAny[T any](value any) bool {
	_, ok := value.(T)
	return ok
}

func TestBuildClientConfigSaveConfig(t *testing.T) {
	tests := map[string]struct {
		save         types.Bool
		rollback     types.Int64
		env          map[string]string
		wantSave     bool
		wantRollback int64
		wantErr      bool
	}{
		"default off":               {wantSave: false},
		"save":                      {save: types.BoolValue(true), wantSave: true},
		"save and rollback":         {save: types.BoolValue(true), rollback: types.Int64Value(10), wantSave: true, wantRollback: 10},
		"from the environment":      {env: map[string]string{"FE_SAVE_CONFIG": "true", "FE_ROLLBACK_REBOOT": "15"}, wantSave: true, wantRollback: 15},
		"config wins":               {save: types.BoolValue(false), env: map[string]string{"FE_SAVE_CONFIG": "true"}, wantSave: false},
		"rollback without save":     {rollback: types.Int64Value(10), wantErr: true},
		"rollback with save false":  {save: types.BoolValue(false), rollback: types.Int64Value(10), env: map[string]string{"FE_SAVE_CONFIG": "true"}, wantErr: true},
		"rollback from env no save": {env: map[string]string{"FE_ROLLBACK_REBOOT": "10"}, wantErr: true},
		"rollback below the device minimum": {
			save: types.BoolValue(true), rollback: types.Int64Value(1), wantErr: true,
		},
		"rollback above the device maximum": {
			save: types.BoolValue(true), env: map[string]string{"FE_ROLLBACK_REBOOT": "361"}, wantErr: true,
		},
		"bad FE_SAVE_CONFIG":    {env: map[string]string{"FE_SAVE_CONFIG": "yes please"}, wantErr: true},
		"unknown save_config":   {save: types.BoolUnknown(), wantErr: true},
		"unknown rollback":      {save: types.BoolValue(true), rollback: types.Int64Unknown(), wantErr: true},
		"rollback 360 accepted": {save: types.BoolValue(true), rollback: types.Int64Value(360), wantSave: true, wantRollback: 360},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			m := baseModel()
			m.SaveConfig, m.RollbackReboot = tc.save, tc.rollback
			cfg, diags := buildClientConfig(m, envOf(tc.env))
			if diags.HasError() != tc.wantErr {
				t.Fatalf("HasError = %v, want %v: %v", diags.HasError(), tc.wantErr, diags)
			}
			if tc.wantErr {
				return
			}
			if cfg.SaveConfig != tc.wantSave || cfg.RollbackReboot != tc.wantRollback {
				t.Fatalf("SaveConfig = %v, RollbackReboot = %d; want %v, %d",
					cfg.SaveConfig, cfg.RollbackReboot, tc.wantSave, tc.wantRollback)
			}
		})
	}
}

func TestValidateConfigRollbackReboot(t *testing.T) {
	boolean := func(v bool) tftypes.Value { return tftypes.NewValue(tftypes.Bool, v) }
	number := func(v int64) tftypes.Value { return tftypes.NewValue(tftypes.Number, v) }
	tests := map[string]struct {
		values  map[string]tftypes.Value
		wantErr bool
	}{
		"rollback with save_config":       {map[string]tftypes.Value{"save_config": boolean(true), "rollback_reboot": number(10)}, false},
		"rollback with save_config false": {map[string]tftypes.Value{"save_config": boolean(false), "rollback_reboot": number(10)}, true},
		// save_config may come from FE_SAVE_CONFIG; Configure checks it.
		"rollback, save_config unset": {map[string]tftypes.Value{"rollback_reboot": number(10)}, false},
		"save_config alone":           {map[string]tftypes.Value{"save_config": boolean(true)}, false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			diags := validateConfigDiags(t, tc.values)
			if got := diags.HasError(); got != tc.wantErr {
				t.Fatalf("HasError = %v, want %v: %v", got, tc.wantErr, diags)
			}
		})
	}
}
