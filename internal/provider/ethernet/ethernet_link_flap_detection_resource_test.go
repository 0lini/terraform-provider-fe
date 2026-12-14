// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package ethernet

import (
	"testing"

	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"terraform-provider-fe/internal/provider/client"
)

func TestEthernetLinkFlapDetectionValidateConfig(t *testing.T) {
	for _, test := range []struct {
		name                string
		interval, threshold types.Int64
		invalid             []string
	}{
		{"minimum", types.Int64Value(2), types.Int64Value(1), nil},
		{"maximum", types.Int64Value(600), types.Int64Value(9999), nil},
		{"defaults", types.Int64Value(60), types.Int64Value(20), nil},
		{"interval below minimum", types.Int64Value(1), types.Int64Value(20), []string{"interval"}},
		{"interval above maximum", types.Int64Value(601), types.Int64Value(20), []string{"interval"}},
		{"threshold below minimum", types.Int64Value(60), types.Int64Value(0), []string{"threshold"}},
		{"threshold above maximum", types.Int64Value(60), types.Int64Value(10000), []string{"threshold"}},
		{"both invalid", types.Int64Value(0), types.Int64Value(10000), []string{"interval", "threshold"}},
		{"negative values", types.Int64Value(-1), types.Int64Value(-1), []string{"interval", "threshold"}},
		{"null", types.Int64Null(), types.Int64Null(), nil},
		{"unknown", types.Int64Unknown(), types.Int64Unknown(), nil},
		{"null interval with invalid threshold", types.Int64Null(), types.Int64Value(10000), []string{"threshold"}},
		{"unknown threshold with invalid interval", types.Int64Value(601), types.Int64Unknown(), []string{"interval"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			instance := &ethernetLinkFlapDetectionResource{}
			var schemaResponse resource.SchemaResponse
			instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
			raw := ethernetLinkFlapDetectionTestRaw(t, schemaResponse.Schema.Type(), map[string]any{})
			var attributes map[string]tftypes.Value
			if err := raw.As(&attributes); err != nil {
				t.Fatal(err)
			}
			for name, value := range map[string]types.Int64{"interval": test.interval, "threshold": test.threshold} {
				terraformValue, err := value.ToTerraformValue(ctx)
				if err != nil {
					t.Fatal(err)
				}
				attributes[name] = terraformValue
			}
			config := tfsdk.Config{Schema: schemaResponse.Schema, Raw: tftypes.NewValue(raw.Type(), attributes)}
			var response resource.ValidateConfigResponse
			instance.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: config}, &response)
			if len(response.Diagnostics.Errors()) != len(test.invalid) {
				t.Fatalf("diagnostics = %v, want errors for %v", response.Diagnostics, test.invalid)
			}
			for index, name := range test.invalid {
				diagnostic, ok := response.Diagnostics.Errors()[index].(diag.DiagnosticWithPath)
				if !ok || !diagnostic.Path().Equal(path.Root(name)) {
					t.Fatalf("expected validation error for %s: %v", name, response.Diagnostics)
				}
			}
		})
	}
}

func TestEthernetLinkFlapDetectionActionConfig(t *testing.T) {
	for _, test := range []struct {
		name                               string
		enabled, generateTrap, disablePort types.Bool
		wantError                          bool
	}{
		{"enabled without actions", types.BoolValue(true), types.BoolNull(), types.BoolNull(), true},
		{"enabled with both false", types.BoolValue(true), types.BoolValue(false), types.BoolValue(false), true},
		{"enabled with trap false", types.BoolValue(true), types.BoolValue(false), types.BoolNull(), true},
		{"enabled with disable false", types.BoolValue(true), types.BoolNull(), types.BoolValue(false), true},
		{"trap only", types.BoolValue(true), types.BoolValue(true), types.BoolNull(), false},
		{"disable only", types.BoolValue(true), types.BoolNull(), types.BoolValue(true), false},
		{"trap true disable false", types.BoolValue(true), types.BoolValue(true), types.BoolValue(false), false},
		{"trap false disable true", types.BoolValue(true), types.BoolValue(false), types.BoolValue(true), false},
		{"both actions", types.BoolValue(true), types.BoolValue(true), types.BoolValue(true), false},
		{"disabled", types.BoolValue(false), types.BoolValue(false), types.BoolValue(false), false},
		{"disabled with trap", types.BoolValue(false), types.BoolValue(true), types.BoolNull(), true},
		{"disabled with port action", types.BoolValue(false), types.BoolNull(), types.BoolValue(true), true},
		{"disabled with unknown trap", types.BoolValue(false), types.BoolUnknown(), types.BoolValue(false), false},
		{"enabled omitted", types.BoolNull(), types.BoolNull(), types.BoolNull(), false},
		{"enabled unknown", types.BoolUnknown(), types.BoolValue(false), types.BoolValue(false), false},
		{"trap unknown", types.BoolValue(true), types.BoolUnknown(), types.BoolValue(false), false},
		{"disable unknown", types.BoolValue(true), types.BoolValue(false), types.BoolUnknown(), false},
		{"both actions unknown", types.BoolValue(true), types.BoolUnknown(), types.BoolUnknown(), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			instance := &ethernetLinkFlapDetectionResource{}
			var schemaResponse resource.SchemaResponse
			instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
			raw := ethernetLinkFlapDetectionTestRaw(t, schemaResponse.Schema.Type(), map[string]any{})
			var attributes map[string]tftypes.Value
			if err := raw.As(&attributes); err != nil {
				t.Fatal(err)
			}
			for name, value := range map[string]types.Bool{"enabled": test.enabled, "generate_trap": test.generateTrap, "disable_port": test.disablePort} {
				terraformValue, err := value.ToTerraformValue(ctx)
				if err != nil {
					t.Fatal(err)
				}
				attributes[name] = terraformValue
			}
			config := tfsdk.Config{Schema: schemaResponse.Schema, Raw: tftypes.NewValue(raw.Type(), attributes)}
			var response resource.ValidateConfigResponse
			instance.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: config}, &response)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("diagnostics = %v, want error %t", response.Diagnostics, test.wantError)
			}
			if test.wantError {
				if len(response.Diagnostics) != 1 {
					t.Fatalf("expected one validation error: %v", response.Diagnostics)
				}
				diagnostic, ok := response.Diagnostics[0].(diag.DiagnosticWithPath)
				if !ok || !diagnostic.Path().Equal(path.Root("enabled")) {
					t.Fatalf("expected enabled error explaining required actions: %v", response.Diagnostics)
				}
				if test.enabled.ValueBool() {
					if diagnostic.Detail() != "When enabled is true, generate_trap or disable_port must be set to true." {
						t.Fatalf("unexpected missing-action diagnostic: %v", response.Diagnostics)
					}
				} else if diagnostic.Summary() != "Link-flap action with detection disabled" {
					t.Fatalf("unexpected disabled-action diagnostic: %v", response.Diagnostics)
				}
			}
		})
	}
}

func TestEthernetLinkFlapDetectionEffectiveActions(t *testing.T) {
	for _, test := range []struct {
		name                               string
		currentEnabled                     bool
		enabled, generateTrap, disablePort types.Bool
		wantError                          bool
	}{
		{"enabled omitted", true, types.BoolNull(), types.BoolValue(false), types.BoolValue(false), true},
		{"enabled unknown", true, types.BoolUnknown(), types.BoolValue(false), types.BoolValue(false), true},
		{"enable without actions", false, types.BoolValue(true), types.BoolValue(false), types.BoolValue(false), true},
		{"explicitly disabled", true, types.BoolValue(false), types.BoolValue(false), types.BoolValue(false), false},
		{"already disabled", false, types.BoolNull(), types.BoolValue(false), types.BoolValue(false), false},
		{"trap preserved", true, types.BoolNull(), types.BoolNull(), types.BoolValue(false), false},
		{"disable preserved", true, types.BoolNull(), types.BoolValue(false), types.BoolNull(), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			current := map[string]any{"enabled": test.currentEnabled, "generateTrap": true, "disablePort": true, "interval": 60, "threshold": 20}
			patches := 0
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				switch {
				case request.Method == http.MethodGet && request.URL.Path == ethernetLinkFlapDetectionPath:
					fmt.Fprint(writer, ethernetLinkFlapDetectionTestJSON(t, current))
				case request.Method == http.MethodPatch && request.URL.Path == ethernetLinkFlapDetectionPath+"/global":
					patches++
					var body map[string]any
					if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					for name, value := range body {
						current[name] = value
					}
					writer.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
					writer.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			instance := &ethernetLinkFlapDetectionResource{client: client.New(server.URL, "", "", false)}
			model := ethernetLinkFlapDetectionResourceModel{Enabled: test.enabled, GenerateTrap: test.generateTrap, DisablePort: test.disablePort, Interval: types.Int64Value(61)}
			var diagnostics diag.Diagnostics
			instance.write(context.Background(), &model, &diagnostics)
			if diagnostics.HasError() != test.wantError {
				t.Fatalf("diagnostics = %v, want error %v", diagnostics, test.wantError)
			}
			if test.wantError {
				if patches != 0 || diagnostics[0].Summary() != "Missing link-flap detection action" {
					t.Fatalf("invalid effective settings must prevent PATCH: patches=%d, diagnostics=%v", patches, diagnostics)
				}
			} else if patches != 1 {
				t.Fatalf("valid effective settings must allow PATCH, got %d", patches)
			}
		})
	}
}

func TestEthernetLinkFlapDetectionResourceLifecycle(t *testing.T) {
	test := struct {
		name                string
		factory             func() resource.Resource
		readPath, writePath string
		plan, body, reset   map[string]any
	}{
		name: "link-flap", factory: NewEthernetLinkFlapDetectionResource,
		readPath: ethernetLinkFlapDetectionPath, writePath: ethernetLinkFlapDetectionPath + "/global",
		plan:  map[string]any{"enabled": false, "disable_port": false, "generate_trap": false, "interval": 60, "threshold": 20},
		body:  map[string]any{"enabled": false, "disablePort": false, "generateTrap": false, "interval": 60, "threshold": 20},
		reset: map[string]any{"interval": 60, "threshold": 20},
	}

	for _, version := range []string{"9.3.1", "9.4.1"} {
		t.Run(test.name+"/"+version, func(t *testing.T) {
			ctx := context.Background()
			instance := test.factory()
			var metadataResponse resource.MetadataResponse
			instance.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "fe"}, &metadataResponse)
			if metadataResponse.TypeName != "fe_ethernet_link_flap_detection" {
				t.Fatalf("unexpected resource name: %s", metadataResponse.TypeName)
			}
			var schemaResponse resource.SchemaResponse
			instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
			generatedSchema := schemaResponse.Schema
			if diagnostics := generatedSchema.ValidateImplementation(ctx); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			current := make(map[string]any)
			delete(current, "vimGroupSpeedOnly")
			if test.name == "global" {
				current["flowControlModeOperStatus"] = true
			}
			if version == "9.4.1" {
				current["portLockedForConfigChange"] = false
				current["globalPortLockedForConfigChange"] = false
				current["advancedFeatureBandwidthReservationStatus"] = "LOW"
			}
			missing, failWrite, resetting := false, false, false
			patches := 0
			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				requests = append(requests, request.Method+" "+request.URL.Path)
				if request.URL.RawQuery != "" {
					t.Errorf("unexpected query: %s", request.URL.RawQuery)
				}
				writer.Header().Set("Content-Type", "application/json")
				if request.Method == http.MethodGet {
					if request.URL.Path != test.readPath {
						t.Errorf("GET path = %s", request.URL.Path)
					}
					if missing {
						writer.WriteHeader(http.StatusNotFound)
						return
					}
					fmt.Fprint(writer, ethernetLinkFlapDetectionTestJSON(t, current))
					return
				}
				if request.Method != http.MethodPatch || request.URL.Path != test.writePath {
					t.Errorf("unexpected write %s %s", request.Method, request.URL.Path)
				}
				patches++
				var body map[string]any
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				want := test.body
				if resetting {
					want = test.reset
				}
				if ethernetLinkFlapDetectionTestJSON(t, body) != ethernetLinkFlapDetectionTestJSON(t, want) {
					t.Errorf("body = %s, want %s", ethernetLinkFlapDetectionTestJSON(t, body), ethernetLinkFlapDetectionTestJSON(t, want))
				}
				if failWrite {
					writer.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(writer, `{"errorMessage":"write failed"}`)
					return
				}
				for name, value := range body {
					current[name] = value
				}
				writer.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			var configureResponse resource.ConfigureResponse
			configurable, ok := instance.(resource.ResourceWithConfigure)
			if !ok {
				t.Fatalf("%T does not implement resource.ResourceWithConfigure", instance)
			}
			configurable.Configure(ctx, resource.ConfigureRequest{ProviderData: client.New(server.URL, "", "", false)}, &configureResponse)
			if configureResponse.Diagnostics.HasError() {
				t.Fatal(configureResponse.Diagnostics)
			}
			plan := tfsdk.Plan{Schema: generatedSchema, Raw: ethernetLinkFlapDetectionTestRaw(t, generatedSchema.Type(), test.plan)}
			createResponse := resource.CreateResponse{State: tfsdk.State{Schema: generatedSchema}}
			instance.Create(ctx, resource.CreateRequest{Plan: plan}, &createResponse)
			if createResponse.Diagnostics.HasError() {
				t.Fatal(createResponse.Diagnostics)
			}
			if len(requests) != 3 || requests[0] != "GET "+test.readPath || requests[1] != "PATCH "+test.writePath || requests[2] != "GET "+test.readPath {
				t.Fatalf("requests = %v", requests)
			}
			for name, want := range test.plan {
				got := createResponse.State.Raw
				var object map[string]tftypes.Value
				if err := got.As(&object); err != nil {
					t.Fatal(err)
				}
				wantValue := ethernetLinkFlapDetectionTestRaw(t, generatedSchema.Type(), test.plan)
				var wanted map[string]tftypes.Value
				if err := wantValue.As(&wanted); err != nil {
					t.Fatal(err)
				}
				if !object[name].Equal(wanted[name]) {
					t.Errorf("state %s did not preserve %v", name, want)
				}
			}
			updateResponse := resource.UpdateResponse{State: createResponse.State}
			instance.Update(ctx, resource.UpdateRequest{Plan: plan, State: createResponse.State}, &updateResponse)
			if updateResponse.Diagnostics.HasError() {
				t.Fatal(updateResponse.Diagnostics)
			}
			if patches != 1 {
				t.Fatalf("unchanged update must not PATCH: got %d patches", patches)
			}
			readResponse := resource.ReadResponse{State: updateResponse.State}
			instance.Read(ctx, resource.ReadRequest{State: updateResponse.State}, &readResponse)
			if readResponse.Diagnostics.HasError() {
				t.Fatal(readResponse.Diagnostics)
			}
			for _, state := range []tfsdk.State{updateResponse.State, readResponse.State} {
				var model ethernetLinkFlapDetectionResourceModel
				if diagnostics := state.Get(ctx, &model); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
			}
			resetting = true
			var deleteResponse resource.DeleteResponse
			instance.Delete(ctx, resource.DeleteRequest{State: readResponse.State}, &deleteResponse)
			if deleteResponse.Diagnostics.HasError() {
				t.Fatal(deleteResponse.Diagnostics)
			}
			failWrite = true
			instance.Delete(ctx, resource.DeleteRequest{State: readResponse.State}, &deleteResponse)
			if !deleteResponse.Diagnostics.HasError() {
				t.Fatal("failed reset must report an error")
			}
			missing = true
			instance.Read(ctx, resource.ReadRequest{State: readResponse.State}, &readResponse)
			if readResponse.Diagnostics.HasError() || !readResponse.State.Raw.IsNull() {
				t.Fatalf("404 must remove state: %v", readResponse.Diagnostics)
			}
		})
	}
}

func TestEthernetLinkFlapDetectionAdoptsExistingSettings(t *testing.T) {
	for _, test := range []struct {
		name                string
		enabled             bool
		values, wantBody    map[string]any
		readFail, patchFail bool
	}{
		{name: "matching", values: map[string]any{"enabled": false, "interval": 60}},
		{name: "omitted settings", enabled: true, values: map[string]any{"interval": 60}},
		{name: "only changed false", enabled: true, values: map[string]any{"enabled": false, "interval": 60}, wantBody: map[string]any{"enabled": false}},
		{name: "read failure", enabled: true, values: map[string]any{"enabled": false}, readFail: true},
		{name: "write failure", enabled: true, values: map[string]any{"enabled": false}, wantBody: map[string]any{"enabled": false}, patchFail: true},
	} {
		for _, operation := range []string{"create", "update"} {
			t.Run(test.name+"/"+operation, func(t *testing.T) {
				ctx := context.Background()
				enabled := test.enabled
				reads, patches := 0, 0
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					if request.URL.RawQuery != "" {
						t.Errorf("unexpected query: %s", request.URL.RawQuery)
					}
					if request.Method == http.MethodGet && request.URL.Path == ethernetLinkFlapDetectionPath {
						reads++
						if test.readFail {
							writer.WriteHeader(http.StatusInternalServerError)
							return
						}
						fmt.Fprintf(writer, `{"enabled":%t,"disablePort":false,"generateTrap":false,"interval":60,"threshold":20}`, enabled)
						return
					}
					if request.Method != http.MethodPatch || request.URL.Path != ethernetLinkFlapDetectionPath+"/global" {
						t.Errorf("unexpected request: %s %s", request.Method, request.URL)
					}
					patches++
					var body map[string]any
					if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if ethernetLinkFlapDetectionTestJSON(t, body) != ethernetLinkFlapDetectionTestJSON(t, test.wantBody) {
						t.Errorf("body = %v, want %v", body, test.wantBody)
					}
					if test.patchFail {
						writer.WriteHeader(http.StatusBadRequest)
						return
					}
					enabled = body["enabled"] == true
					writer.WriteHeader(http.StatusNoContent)
				}))
				defer server.Close()
				instance := &ethernetLinkFlapDetectionResource{client: client.New(server.URL, "", "", false)}
				var schemaResponse resource.SchemaResponse
				instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
				values := map[string]any{}
				for name, value := range test.values {
					values[name] = value
				}
				plan := tfsdk.Plan{Schema: schemaResponse.Schema, Raw: ethernetLinkFlapDetectionTestRaw(t, schemaResponse.Schema.Type(), values)}
				var state tfsdk.State
				wantError := test.readFail || test.patchFail
				if operation == "create" {
					response := resource.CreateResponse{State: tfsdk.State{Schema: schemaResponse.Schema}}
					instance.Create(ctx, resource.CreateRequest{Plan: plan}, &response)
					if response.Diagnostics.HasError() != wantError {
						t.Fatalf("unexpected diagnostics: %v", response.Diagnostics)
					}
					state = response.State
				} else {
					prior := tfsdk.State{Schema: schemaResponse.Schema, Raw: plan.Raw}
					response := resource.UpdateResponse{State: prior}
					instance.Update(ctx, resource.UpdateRequest{Plan: plan, State: prior}, &response)
					if response.Diagnostics.HasError() != wantError {
						t.Fatalf("unexpected diagnostics: %v", response.Diagnostics)
					}
					state = response.State
				}
				wantReads, wantPatches := 1, 0
				if test.wantBody != nil && !test.readFail {
					wantPatches = 1
					if !test.patchFail {
						wantReads++
					}
				}
				if reads != wantReads || patches != wantPatches {
					t.Fatalf("GETs = %d, PATCHes = %d; want %d and %d", reads, patches, wantReads, wantPatches)
				}
				if !wantError {
					var model ethernetLinkFlapDetectionResourceModel
					if diagnostics := state.Get(ctx, &model); diagnostics.HasError() {
						t.Fatal(diagnostics)
					}
					if !model.Enabled.Equal(types.BoolValue(enabled)) || !model.Interval.Equal(types.Int64Value(60)) || !model.Threshold.Equal(types.Int64Value(20)) {
						t.Fatalf("state did not adopt device settings: %+v", model)
					}
				}
			})
		}
	}
}

func TestEthernetLinkFlapDetectionConfigurationDiagnostics(t *testing.T) {
	factory := NewEthernetLinkFlapDetectionResource

	ctx := context.Background()

	instance := factory()
	var response resource.ConfigureResponse
	configurable, ok := instance.(resource.ResourceWithConfigure)
	if !ok {
		t.Fatalf("%T does not implement resource.ResourceWithConfigure", instance)
	}
	configurable.Configure(ctx, resource.ConfigureRequest{ProviderData: "wrong"}, &response)
	if !response.Diagnostics.HasError() {
		t.Fatal("invalid resource provider data must be rejected")
	}
}

func ethernetLinkFlapDetectionTestRaw(t *testing.T, schemaType attr.Type, values map[string]any) tftypes.Value {
	t.Helper()
	value, err := ethernetAttributeValue(context.Background(), schemaType, values)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := value.ToTerraformValue(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func ethernetLinkFlapDetectionTestJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}
