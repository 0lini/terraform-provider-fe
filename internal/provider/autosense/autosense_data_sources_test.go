// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package autosense

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	gen_ds_autosense "terraform-provider-fe/internal/provider/autosense/generated/datasource_autosense"
	gen_ds_autosense_port "terraform-provider-fe/internal/provider/autosense/generated/datasource_autosense_port"
	gen_ds_autosense_port_states "terraform-provider-fe/internal/provider/autosense/generated/datasource_autosense_port_states"
	gen_ds_autosense_ports "terraform-provider-fe/internal/provider/autosense/generated/datasource_autosense_ports"
)

// TestAutosenseAttributeValue verifies scalar, custom nested object, and nested
// set API values are reconstructed with their exact generated Terraform types.
func TestAutosenseAttributeValue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	portSchema := gen_ds_autosense_port.AutosensePortDataSourceSchema(ctx)
	portValue, err := autosenseAttributeValue(ctx, portSchema.Attributes["port"].GetType(), "1:1")
	if err != nil {
		t.Fatalf("convert port: %s", err)
	}
	if _, ok := portValue.(basetypes.StringValue); !ok {
		t.Fatalf("port has type %T, want basetypes.StringValue", portValue)
	}

	globalSchema := gen_ds_autosense.AutosenseDataSourceSchema(ctx)
	dot1xValue, err := autosenseAttributeValue(ctx, globalSchema.Attributes["dot1x_multihost"].GetType(), map[string]any{
		"eap_mac_max":     int64(4),
		"mac_max":         int64(8),
		"non_eap_mac_max": int64(6),
	})
	if err != nil {
		t.Fatalf("convert global nested object: %s", err)
	}
	if _, ok := dot1xValue.(gen_ds_autosense.Dot1xMultihostValue); !ok {
		t.Fatalf("dot1x_multihost has type %T, want Dot1xMultihostValue", dot1xValue)
	}

	portsSchema := gen_ds_autosense_ports.AutosensePortsDataSourceSchema(ctx)
	portsValue, err := autosenseAttributeValue(ctx, portsSchema.Attributes["autosense_ports"].GetType(), []any{
		map[string]any{
			"port_name": "1:1",
			"port_settings": map[string]any{
				"enable":        true,
				"nsi":           int64(0),
				"wait_interval": int64(35),
			},
		},
	})
	if err != nil {
		t.Fatalf("convert ports nested set: %s", err)
	}
	if _, ok := portsValue.(basetypes.SetValue); !ok {
		t.Fatalf("autosense_ports has type %T, want basetypes.SetValue", portsValue)
	}

	statesSchema := gen_ds_autosense_port_states.AutosensePortStatesDataSourceSchema(ctx)
	statesValue, err := autosenseAttributeValue(ctx, statesSchema.Attributes["autosense_port_states"].GetType(), []any{
		map[string]any{"port_name": "1:1", "state": "NO_AUTOSENSE"},
	})
	if err != nil {
		t.Fatalf("convert states nested set: %s", err)
	}
	if _, ok := statesValue.(basetypes.SetValue); !ok {
		t.Fatalf("autosense_port_states has type %T, want basetypes.SetValue", statesValue)
	}
}
