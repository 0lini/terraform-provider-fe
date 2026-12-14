// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package ethernet

import (
	"testing"

	"context"
	"encoding/json"
	"fmt"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"net/http"
	"net/http/httptest"

	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"terraform-provider-fe/internal/provider/client"
)

func TestEthernetGlobalResourcesImport(t *testing.T) {
	for _, test := range []struct {
		name      string
		factory   func() resource.Resource
		endpoint  string
		body      string
		attribute string
		expected  attr.Value
	}{
		{"port global", NewEthernetPortGlobalResource, ethernetPortGlobalPath, `{"flowControlMode":true,"flowControlModeOperStatus":false,"advancedFeatureBandwidthReservation":"HIGH"}`, "flow_control_mode", types.BoolValue(true)},
		{"link-flap detection", NewEthernetLinkFlapDetectionResource, ethernetLinkFlapDetectionPath, `{"enabled":true,"generateTrap":true,"disablePort":false,"interval":60,"threshold":20}`, "interval", types.Int64Value(60)},
	} {
		for _, status := range []int{http.StatusOK, http.StatusNotFound, http.StatusInternalServerError} {
			t.Run(fmt.Sprintf("%s/%d", test.name, status), func(t *testing.T) {
				ctx := context.Background()
				calls := 0
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					calls++
					if request.Method != http.MethodGet || request.URL.Path != test.endpoint {
						t.Errorf("import refresh must only read global settings: %s %s", request.Method, request.URL.Path)
					}
					writer.WriteHeader(status)
					fmt.Fprint(writer, test.body)
				}))
				defer server.Close()
				instance := test.factory()
				var schemaResponse resource.SchemaResponse
				instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
				importer, ok := instance.(resource.ResourceWithImportState)
				if !ok {
					t.Fatalf("%T must implement ResourceWithImportState", instance)
				}
				if !strings.Contains(schemaResponse.Schema.MarkdownDescription, "requires the literal import ID `global`") {
					t.Fatal("schema documentation must specify the required global import ID")
				}
				for _, id := range []string{"", "arbitrary", "GLOBAL", " global ", "1:2"} {
					t.Run("invalid ID/"+id, func(t *testing.T) {
						response := resource.ImportStateResponse{State: tfsdk.State{Schema: schemaResponse.Schema}}
						importer.ImportState(ctx, resource.ImportStateRequest{ID: id}, &response)
						if !response.Diagnostics.HasError() || !response.State.Raw.IsNull() || calls != 0 {
							t.Fatalf("invalid import ID %q must be rejected without initializing state or making HTTP requests: %v", id, response.Diagnostics)
						}
						if len(response.Diagnostics) != 1 || !strings.Contains(response.Diagnostics[0].Detail(), `must be exactly "global"`) {
							t.Fatalf("expected an error explaining the required global ID: %v", response.Diagnostics)
						}
					})
				}
				importResponse := resource.ImportStateResponse{State: tfsdk.State{Schema: schemaResponse.Schema}}
				importer.ImportState(ctx, resource.ImportStateRequest{ID: "global"}, &importResponse)
				if importResponse.Diagnostics.HasError() || importResponse.State.Raw.IsNull() || calls != 0 {
					t.Fatalf("import must initialize state without HTTP requests: diagnostics = %v, state = %s, calls = %d", importResponse.Diagnostics, importResponse.State.Raw, calls)
				}
				var configureResponse resource.ConfigureResponse
				configurable, ok := instance.(resource.ResourceWithConfigure)
				if !ok {
					t.Fatalf("%T must implement resource.ResourceWithConfigure", instance)
				}
				configurable.Configure(ctx, resource.ConfigureRequest{ProviderData: client.New(server.URL, "", "", false)}, &configureResponse)
				if configureResponse.Diagnostics.HasError() {
					t.Fatal(configureResponse.Diagnostics)
				}
				readResponse := resource.ReadResponse{State: importResponse.State}
				instance.Read(ctx, resource.ReadRequest{State: importResponse.State}, &readResponse)
				if readResponse.Diagnostics.HasError() != (status == http.StatusInternalServerError) || calls != 1 {
					t.Fatalf("refresh diagnostics = %v, calls = %d", readResponse.Diagnostics, calls)
				}
				if status == http.StatusNotFound {
					if !readResponse.State.Raw.IsNull() {
						t.Fatal("missing global settings must be removed from state")
					}
					return
				}
				if status != http.StatusOK {
					return
				}
				var attributes map[string]tftypes.Value
				if err := readResponse.State.Raw.As(&attributes); err != nil {
					t.Fatal(err)
				}
				expected, err := test.expected.ToTerraformValue(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if !attributes[test.attribute].Equal(expected) {
					t.Fatalf("imported %s = %s, want %s", test.attribute, attributes[test.attribute], expected)
				}
			})
		}
	}
}

func TestEthernetPortGlobalDestroyLeavesDeviceConfigured(t *testing.T) {
	ctx := context.Background()
	instance := &ethernetPortGlobalResource{}
	var schemaResponse resource.SchemaResponse
	instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
	state := tfsdk.State{Schema: schemaResponse.Schema, Raw: ethernetPortGlobalTestRaw(t, schemaResponse.Schema.Type(), map[string]any{"flow_control_mode": true})}
	response := resource.DeleteResponse{State: state}
	instance.Delete(ctx, resource.DeleteRequest{State: state}, &response)
	if response.Diagnostics.HasError() || !response.State.Raw.IsNull() {
		t.Fatalf("destroy must remove state without a configured client: %v", response.Diagnostics)
	}
}

func TestEthernetPortGlobalAdoption(t *testing.T) {
	for _, test := range []struct {
		name     string
		status   int
		readOnly bool
	}{
		{"matching", http.StatusOK, false},
		{"read-only", http.StatusOK, true},
		{"missing", http.StatusNotFound, false},
		{"failed read", http.StatusInternalServerError, false},
	} {
		for _, operation := range []string{"create", "update"} {
			t.Run(test.name+"/"+operation, func(t *testing.T) {
				ctx := context.Background()
				requests := 0
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					requests++
					if request.Method != http.MethodGet || request.URL.Path != ethernetPortGlobalPath {
						t.Errorf("adoption must only read existing global settings: %s %s", request.Method, request.URL.Path)
					}
					writer.WriteHeader(test.status)
					fmt.Fprint(writer, `{"flowControlMode":false,"advancedFeatureBandwidthReservation":"HIGH"}`)
				}))
				defer server.Close()
				instance := &ethernetPortGlobalResource{client: client.New(server.URL, "", "", false)}
				var schemaResponse resource.SchemaResponse
				instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
				values := map[string]any{}
				if !test.readOnly {
					values["flow_control_mode"] = false
				}
				plan := tfsdk.Plan{Schema: schemaResponse.Schema, Raw: ethernetPortGlobalTestRaw(t, schemaResponse.Schema.Type(), values)}
				state := tfsdk.State{Schema: schemaResponse.Schema, Raw: plan.Raw}
				var diagnostics diag.Diagnostics
				if operation == "create" {
					response := resource.CreateResponse{State: tfsdk.State{Schema: schemaResponse.Schema}}
					instance.Create(ctx, resource.CreateRequest{Plan: plan}, &response)
					diagnostics, state = response.Diagnostics, response.State
				} else {
					response := resource.UpdateResponse{State: state}
					instance.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, &response)
					diagnostics, state = response.Diagnostics, response.State
				}
				if diagnostics.HasError() != (test.status != http.StatusOK) || requests != 1 {
					t.Fatalf("diagnostics = %v, requests = %d", diagnostics, requests)
				}
				if diagnostics.HasError() {
					return
				}
				var model ethernetPortGlobalResourceModel
				if stateDiagnostics := state.Get(ctx, &model); stateDiagnostics.HasError() {
					t.Fatal(stateDiagnostics)
				}
				if model.AdvancedFeatureBandwidthReservation.ValueString() != "HIGH" || !model.FlowControlMode.Equal(types.BoolValue(false)) {
					t.Fatalf("existing global settings not adopted: %v", model)
				}
				response := resource.DeleteResponse{State: state}
				instance.Delete(ctx, resource.DeleteRequest{State: state}, &response)
				if response.Diagnostics.HasError() || !response.State.Raw.IsNull() || requests != 1 {
					t.Fatal("destroy must remove state without contacting the device")
				}
			})
		}
	}
}

func TestEthernetPortGlobalResourceLifecycle(t *testing.T) {
	test := struct {
		name                string
		factory             func() resource.Resource
		readPath, writePath string
		plan, body          map[string]any
	}{
		name: "global", factory: NewEthernetPortGlobalResource,
		readPath: ethernetPortGlobalPath, writePath: ethernetPortGlobalPath,
		plan: map[string]any{"flow_control_mode": false, "advanced_feature_bandwidth_reservation": "LOW"},
		body: map[string]any{"flowControlMode": false, "advancedFeatureBandwidthReservation": "LOW"},
	}

	for _, version := range []string{"9.3.1", "9.4.1"} {
		t.Run(test.name+"/"+version, func(t *testing.T) {
			ctx := context.Background()
			instance := test.factory()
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
			missing, failWrite := false, false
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
					fmt.Fprint(writer, ethernetPortGlobalTestJSON(t, current))
					return
				}
				if request.Method != http.MethodPatch || request.URL.Path != test.writePath {
					t.Errorf("unexpected write %s %s", request.Method, request.URL.Path)
				}
				var body map[string]any
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				want := test.body
				if ethernetPortGlobalTestJSON(t, body) != ethernetPortGlobalTestJSON(t, want) {
					t.Errorf("body = %s, want %s", ethernetPortGlobalTestJSON(t, body), ethernetPortGlobalTestJSON(t, want))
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
			plan := tfsdk.Plan{Schema: generatedSchema, Raw: ethernetPortGlobalTestRaw(t, generatedSchema.Type(), test.plan)}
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
				wantValue := ethernetPortGlobalTestRaw(t, generatedSchema.Type(), test.plan)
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
			readResponse := resource.ReadResponse{State: updateResponse.State}
			instance.Read(ctx, resource.ReadRequest{State: updateResponse.State}, &readResponse)
			if readResponse.Diagnostics.HasError() {
				t.Fatal(readResponse.Diagnostics)
			}
			for _, state := range []tfsdk.State{updateResponse.State, readResponse.State} {
				var model ethernetPortGlobalResourceModel
				if diagnostics := state.Get(ctx, &model); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
			}
			requestCount := len(requests)
			configured := ethernetPortGlobalTestJSON(t, current)
			deleteResponse := resource.DeleteResponse{State: readResponse.State}
			instance.Delete(ctx, resource.DeleteRequest{State: readResponse.State}, &deleteResponse)
			if deleteResponse.Diagnostics.HasError() || !deleteResponse.State.Raw.IsNull() || len(requests) != requestCount || ethernetPortGlobalTestJSON(t, current) != configured {
				t.Fatal("destroy must remove state and leave the device unchanged")
			}
			failWrite = true
			for name := range test.body {
				delete(current, name)
			}
			var failedUpdate resource.UpdateResponse
			instance.Update(ctx, resource.UpdateRequest{Plan: plan, State: readResponse.State}, &failedUpdate)
			if !failedUpdate.Diagnostics.HasError() {
				t.Fatal("failed modification must report an error")
			}
			missing = true
			instance.Read(ctx, resource.ReadRequest{State: readResponse.State}, &readResponse)
			if readResponse.Diagnostics.HasError() || !readResponse.State.Raw.IsNull() {
				t.Fatalf("404 must remove state: %v", readResponse.Diagnostics)
			}
		})
	}
}

func TestEthernetPortGlobalResourceOpenapiVersion(t *testing.T) {
	test := struct {
		name, endpoint, attribute, apiAttribute string
		factory                                 func() resource.Resource
	}{"global", ethernetPortGlobalPath, "global_port_locked_for_config_change", "globalPortLockedForConfigChange", NewEthernetPortGlobalResource}

	for _, version := range []string{"0.1.9.9", "0.1.13.0", "0.1.13.1", "0.1.14.0", "0.1.14.1", "0.1.14.7", "0.1.100.0"} {
		for _, operation := range []string{"create", "update", "read", "omitted"} {
			for _, locked := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/%s/%t", test.name, version, operation, locked), func(t *testing.T) {
					ctx := context.Background()
					var patchBody map[string]any
					var logins, discoveries int
					server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
						if request.URL.Path == "/v0/operation/auth-token/:generate" {
							logins++
							fmt.Fprint(writer, `{"token":"ethernet-token"}`)
							return
						}
						if request.Header.Get("X-Auth-Token") != "ethernet-token" {
							t.Error("request missing login token")
						}
						if request.URL.Path == "/v0/state/openapi" {
							discoveries++
							fmt.Fprintf(writer, `{"application":%q}`, version)
							return
						}
						if request.URL.Path == "/v0/state/system" {
							fmt.Fprint(writer, `{"sysName":"7520-48YE-8CE-FabricEngine"}`)
							return
						}
						if request.URL.Path != test.endpoint {
							t.Errorf("unexpected endpoint: %s", request.URL.Path)
						}
						if request.Method == http.MethodPatch {
							if err := json.NewDecoder(request.Body).Decode(&patchBody); err != nil {
								t.Error(err)
							}
							writer.WriteHeader(http.StatusNoContent)
							return
						}
						currentLock := locked
						if patchBody == nil && (operation == "create" || operation == "update") {
							currentLock = !locked
						}
						fmt.Fprint(writer, ethernetPortGlobalTestJSON(t, map[string]any{
							test.apiAttribute: currentLock, "enabled": false, "flowControlMode": false,
							"advancedFeatureBandwidthReservationStatus": "HIGH",
						}))
					}))
					defer server.Close()
					instance := test.factory()
					var schemaResponse resource.SchemaResponse
					instance.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
					resourceSchema := schemaResponse.Schema
					var configureResponse resource.ConfigureResponse
					configurable, ok := instance.(resource.ResourceWithConfigure)
					if !ok {
						t.Fatalf("%T does not implement resource.ResourceWithConfigure", instance)
					}
					configurable.Configure(ctx, resource.ConfigureRequest{ProviderData: client.New(server.URL, "user", "password", false)}, &configureResponse)
					if configureResponse.Diagnostics.HasError() {
						t.Fatal(configureResponse.Diagnostics)
					}
					values := map[string]any{test.attribute: locked}
					if test.name == "interface" {
						values["port"], values["enabled"] = "1:3", false
					} else {
						values["flow_control_mode"] = false
					}
					if operation == "omitted" {
						delete(values, test.attribute)
					}
					plan := tfsdk.Plan{Schema: resourceSchema, Raw: ethernetPortGlobalTestRaw(t, resourceSchema.Type(), values)}
					state := tfsdk.State{Schema: resourceSchema, Raw: plan.Raw}
					var diagnostics diag.Diagnostics
					switch operation {
					case "create", "omitted":
						response := resource.CreateResponse{State: tfsdk.State{Schema: resourceSchema}}
						instance.Create(ctx, resource.CreateRequest{Plan: plan}, &response)
						diagnostics, state = response.Diagnostics, response.State
					case "update":
						response := resource.UpdateResponse{State: state}
						instance.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, &response)
						diagnostics, state = response.Diagnostics, response.State
					case "read":
						response := resource.ReadResponse{State: state}
						instance.Read(ctx, resource.ReadRequest{State: state}, &response)
						diagnostics, state = response.Diagnostics, response.State
					}
					lockSupported := version == "0.1.14.1" || version == "0.1.14.7" || version == "0.1.100.0"
					wantError := !lockSupported && (operation == "create" || operation == "update")
					if diagnostics.HasError() != wantError {
						t.Fatalf("diagnostics = %v, want error %t", diagnostics, wantError)
					}
					if logins != 1 || discoveries != 1 {
						t.Fatalf("logins = %d, discoveries = %d, want one each", logins, discoveries)
					}
					if wantError {
						if patchBody != nil || len(diagnostics.Errors()) != 1 || !strings.Contains(diagnostics.Errors()[0].Detail(), "0.1.14.1") || !strings.Contains(diagnostics.Errors()[0].Detail(), version) {
							t.Fatalf("expected version diagnostic without PATCH: %v, body %v", diagnostics, patchBody)
						}
						return
					}
					var lockState types.Bool
					if stateDiagnostics := state.GetAttribute(ctx, path.Root(test.attribute), &lockState); stateDiagnostics.HasError() {
						t.Fatal(stateDiagnostics)
					}
					if lockState.IsUnknown() || lockState.IsNull() == lockSupported || (lockSupported && lockState.ValueBool() != locked) {
						t.Fatalf("unexpected lock state: %v", lockState)
					}
					if operation != "read" {
						value, present := patchBody[test.apiAttribute]
						if operation == "omitted" && present || operation != "omitted" && (!present || value != locked) {
							t.Fatalf("unexpected lock PATCH: %v", patchBody)
						}
					}
					if test.name == "global" {
						var status types.String
						if stateDiagnostics := state.GetAttribute(ctx, path.Root("advanced_feature_bandwidth_reservation_status"), &status); stateDiagnostics.HasError() {
							t.Fatal(stateDiagnostics)
						}
						statusSupported := version != "0.1.9.9" && version != "0.1.13.0"
						if status.IsUnknown() || status.IsNull() == statusSupported || (statusSupported && status.ValueString() != "HIGH") {
							t.Fatalf("unexpected reservation status: %v", status)
						}
						if _, present := patchBody["advancedFeatureBandwidthReservationStatus"]; present {
							t.Fatal("read-only reservation status included in PATCH")
						}
					}
				})
			}
		}
	}
}

func TestEthernetPortGlobalRequestConversion(t *testing.T) {
	global := ethernetPortGlobalResourceModel{FlowControlMode: types.BoolValue(false), FlowControlModeOperStatus: types.BoolValue(true)}
	encoded := ethernetPortGlobalTestJSON(t, (&ethernetPortGlobalResource{}).requestBody(&global))
	if encoded != `{"flowControlMode":false}` {
		t.Fatalf("read-only field leaked: %s", encoded)
	}
}

func TestEthernetPortGlobalConfigurationDiagnostics(t *testing.T) {
	factory := NewEthernetPortGlobalResource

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
func ethernetPortGlobalTestRaw(t *testing.T, schemaType attr.Type, values map[string]any) tftypes.Value {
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

func ethernetPortGlobalTestJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}
