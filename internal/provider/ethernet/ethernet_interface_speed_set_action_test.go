// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package ethernet

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"terraform-provider-fe/internal/provider/client"
)

func TestEthernetInterfaceSpeedSetAction(t *testing.T) {
	for _, test := range []struct {
		name        string
		port, speed any
		scope       any
		status      int
		configured  bool
		wantError   bool
		wantCalls   int
	}{
		{"all VIM ports", "1:2", "10G", false, http.StatusNoContent, true, false, 3},
		{"VIM group", "1:2", "10G", true, http.StatusNoContent, true, false, 3},
		{"AUTO speed", "1:2", "AUTO", true, http.StatusNoContent, true, false, 3},
		{"disable auto-negotiation error", "1:2", "10G", false, http.StatusBadRequest, true, true, 1},
		{"speed error", "1:2", "10G", false, http.StatusBadRequest, true, true, 3},
		{"speed and recovery error", "1:2", "10G", false, http.StatusBadRequest, true, true, 3},
		{"read error", "1:2", "10G", false, http.StatusBadRequest, true, true, 3},
		{"missing port", nil, "10G", false, http.StatusOK, true, true, 0},
		{"unknown port", tftypes.UnknownValue, "10G", false, http.StatusOK, true, true, 0},
		{"empty port", "", "10G", false, http.StatusOK, true, true, 0},
		{"blank port", "  ", "10G", false, http.StatusOK, true, true, 0},
		{"global port settings", "global", "10G", false, http.StatusOK, true, true, 0},
		{"parent segment", "..", "10G", false, http.StatusOK, true, true, 0},
		{"current segment", ".", "10G", false, http.StatusOK, true, true, 0},
		{"CLI-style port", "1/2", "10G", false, http.StatusOK, true, true, 0},
		{"management port", "mgmt", "10G", false, http.StatusOK, true, true, 0},
		{"trailing colon", "1:2:", "10G", false, http.StatusOK, true, true, 0},
		{"missing speed", "1:2", nil, false, http.StatusOK, true, true, 0},
		{"unknown speed", "1:2", tftypes.UnknownValue, false, http.StatusOK, true, true, 0},
		{"empty speed", "1:2", "", false, http.StatusOK, true, true, 0},
		{"blank speed", "1:2", "  ", false, http.StatusOK, true, true, 0},
		{"dual-speed transceiver without scope", "1:2", "1G", nil, http.StatusOK, true, false, 3},
		{"unknown scope", "1:2", "10G", tftypes.UnknownValue, http.StatusOK, true, true, 0},
		{"unconfigured", "1:2", "10G", false, http.StatusOK, false, true, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.Method == http.MethodGet && request.URL.Path == "/rest/openapi/v0/state/openapi" {
					if request.Header.Get("X-Auth-Token") != "test-token" {
						t.Error("version discovery must use the supplied token")
					}
					if err := json.NewEncoder(writer).Encode(map[string]string{"application": "0.1.14.7"}); err != nil {
						t.Error(err)
					}
					return
				}
				if request.Method == http.MethodGet && request.URL.Path == "/rest/openapi/v0/state/system" {
					if err := json.NewEncoder(writer).Encode(map[string]string{"sysName": "7520-48YE-8CE-FabricEngine"}); err != nil {
						t.Error(err)
					}
					return
				}
				calls++
				wantPath := "/rest/openapi/v0/configuration/ports/1:2"
				if request.URL.EscapedPath() != wantPath || request.URL.RawQuery != "" {
					t.Errorf("unexpected request: %s %s", request.Method, request.URL)
				}
				if request.Header.Get("X-Auth-Token") != "test-token" {
					t.Error("missing authentication token")
				}
				if test.wantCalls == 0 {
					t.Error("unexpected device request for invalid configuration")
					writer.WriteHeader(http.StatusBadRequest)
					return
				}
				step := (calls - 1) % test.wantCalls
				speedFailed := test.name == "speed error" || test.name == "speed and recovery error"
				if speedFailed && step == 2 {
					if request.Method != http.MethodPatch {
						t.Errorf("recovery must PATCH, got %s", request.Method)
					}
					var body map[string]any
					if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if len(body) != 1 || body["autoNegotiationEnabled"] != true {
						t.Errorf("recovery must re-enable auto-negotiation, got %v", body)
					}
					if test.name == "speed and recovery error" {
						writer.WriteHeader(test.status)
					} else {
						writer.WriteHeader(http.StatusNoContent)
					}
					return
				}
				if step < 2 {
					if request.Method != http.MethodPatch {
						t.Errorf("step %d must PATCH, got %s", step, request.Method)
					}
					var body map[string]any
					if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if step == 0 {
						if len(body) != 1 || body["autoNegotiationEnabled"] != false {
							t.Errorf("auto-negotiation must be disabled first, got %v", body)
						}
					} else {
						wantFields := 1
						if test.scope != nil {
							wantFields++
						}
						scope, scopePresent := body["vimGroupSpeedOnly"]
						if len(body) != wantFields || body["speed"] != test.speed || scopePresent != (test.scope != nil) || scope != test.scope {
							t.Errorf("unexpected speed body: %v", body)
						}
					}
				} else if request.Method != http.MethodGet || request.ContentLength > 0 {
					t.Errorf("last step must GET the selected port without a body: %s", request.Method)
				}
				if (speedFailed && step == 1) || (test.wantError && step == test.wantCalls-1) {
					writer.WriteHeader(test.status)
					return
				}
				if step == 2 {
					if err := json.NewEncoder(writer).Encode(map[string]any{"speed": test.speed, "autoNegotiationEnabled": false}); err != nil {
						t.Error(err)
					}
					return
				}
				writer.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			instance := NewEthernetInterfaceSpeedSetAction()
			configurable, ok := instance.(action.ActionWithConfigure)
			if !ok {
				t.Fatalf("%T does not implement action.ActionWithConfigure", instance)
			}
			var providerData any
			if test.configured {
				providerData = client.NewWithConfig(client.Config{Host: server.URL + "/rest/openapi", Token: "test-token"})
			}
			var configureResponse action.ConfigureResponse
			configurable.Configure(ctx, action.ConfigureRequest{ProviderData: providerData}, &configureResponse)
			if configureResponse.Diagnostics.HasError() {
				t.Fatal(configureResponse.Diagnostics)
			}
			var schemaResponse action.SchemaResponse
			instance.Schema(ctx, action.SchemaRequest{}, &schemaResponse)
			if len(schemaResponse.Schema.Attributes) != 3 || !schemaResponse.Schema.Attributes["vim_group_speed_only"].IsOptional() || schemaResponse.Schema.Attributes["vim_group_speed_only"].IsRequired() {
				t.Fatal("action must expose port, speed, and optional VIM scope")
			}
			if diagnostics := schemaResponse.Schema.ValidateImplementation(ctx); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			var metadataResponse action.MetadataResponse
			instance.Metadata(ctx, action.MetadataRequest{ProviderTypeName: "fe"}, &metadataResponse)
			if metadataResponse.TypeName != "fe_ethernet_interface_speed_set" {
				t.Fatal(metadataResponse.TypeName)
			}
			config := tfsdk.Config{
				Schema: schemaResponse.Schema,
				Raw: tftypes.NewValue(schemaResponse.Schema.Type().TerraformType(ctx), map[string]tftypes.Value{
					"port": tftypes.NewValue(tftypes.String, test.port), "speed": tftypes.NewValue(tftypes.String, test.speed),
					"vim_group_speed_only": tftypes.NewValue(tftypes.Bool, test.scope),
				}),
			}
			for invocation := 0; invocation < 2; invocation++ {
				var response action.InvokeResponse
				instance.Invoke(ctx, action.InvokeRequest{Config: config}, &response)
				if response.Diagnostics.HasError() != test.wantError || calls != test.wantCalls*(invocation+1) {
					t.Fatalf("diagnostics = %v, calls = %d", response.Diagnostics, calls)
				}
				if test.name == "speed error" || test.name == "speed and recovery error" {
					wantDiagnostics := 1
					if test.name == "speed and recovery error" {
						wantDiagnostics = 2
					}
					if len(response.Diagnostics) != wantDiagnostics || response.Diagnostics[0].Summary() != "Error setting VIM speed" {
						t.Fatalf("speed failure must be preserved: %v", response.Diagnostics)
					}
					if wantDiagnostics == 2 && response.Diagnostics[1].Summary() != "Error re-enabling Ethernet auto-negotiation" {
						t.Fatalf("recovery failure must also be reported: %v", response.Diagnostics)
					}
				}
			}
		})
	}
}

func TestEthernetInterfaceSpeedSetActionPortSchemaValidation(t *testing.T) {
	ctx := context.Background()
	var schemaResponse action.SchemaResponse
	NewEthernetInterfaceSpeedSetAction().Schema(ctx, action.SchemaRequest{}, &schemaResponse)
	attribute, ok := schemaResponse.Schema.Attributes["port"].(schema.StringAttribute)
	if !ok {
		t.Fatal("port must be a string")
	}
	for _, test := range []struct {
		name      string
		port      types.String
		wantError bool
	}{
		{name: "colon", port: types.StringValue("1:2")},
		{name: "slash", port: types.StringValue("1/2"), wantError: true},
		{name: "channel", port: types.StringValue("1:2:3")},
		{name: "global port settings", port: types.StringValue("global"), wantError: true},
		{name: "parent segment", port: types.StringValue(".."), wantError: true},
		{name: "management port", port: types.StringValue("mgmt"), wantError: true},
		{name: "trailing colon", port: types.StringValue("1:2:"), wantError: true},
		{name: "empty", port: types.StringValue(""), wantError: true},
		{name: "unknown", port: types.StringUnknown()},
		{name: "null", port: types.StringNull()},
	} {
		t.Run(test.name, func(t *testing.T) {
			var response validator.StringResponse
			for _, check := range attribute.Validators {
				check.ValidateString(ctx, validator.StringRequest{Path: path.Root("port"), ConfigValue: test.port}, &response)
			}
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatal(response.Diagnostics)
			}
		})
	}
}

func TestEthernetInterfaceSpeedSetActionConfigure(t *testing.T) {
	instance := &ethernetInterfaceSpeedSetAction{}
	var response action.ConfigureResponse
	instance.Configure(context.Background(), action.ConfigureRequest{ProviderData: "wrong"}, &response)
	if !response.Diagnostics.HasError() {
		t.Fatal("expected invalid provider data diagnostic")
	}
}
