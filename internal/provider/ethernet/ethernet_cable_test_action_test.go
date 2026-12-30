// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package ethernet

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"terraform-provider-fe/internal/provider/client"
)

func TestCableTestActionValidateConfig(t *testing.T) {
	for _, test := range []struct {
		name      string
		port      any
		wantError bool
	}{
		{"colon separated", "1:2", false},
		{"multiple digits", "12:34", false},
		{"slash separated", "1/2", true},
		{"missing separator", "12", true},
		{"missing slot", ":2", true},
		{"missing port", "1:", true},
		{"extra component", "1:2:3", true},
		{"nonnumeric", "slot:port", true},
		{"whitespace", " 1:2 ", true},
		{"empty", "", true},
		{"null", nil, false},
		{"unknown", tftypes.UnknownValue, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			instance := NewEthernetCableTestAction()
			var schemaResponse action.SchemaResponse
			instance.Schema(ctx, action.SchemaRequest{}, &schemaResponse)
			config := tfsdk.Config{
				Schema: schemaResponse.Schema,
				Raw: tftypes.NewValue(schemaResponse.Schema.Type().TerraformType(ctx), map[string]tftypes.Value{
					"port": tftypes.NewValue(tftypes.String, test.port),
				}),
			}
			var response action.ValidateConfigResponse
			validatable, ok := instance.(action.ActionWithValidateConfig)
			if !ok {
				t.Fatalf("%T must implement action.ActionWithValidateConfig", instance)
			}
			validatable.ValidateConfig(ctx, action.ValidateConfigRequest{Config: config}, &response)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("diagnostics = %v, want error %t", response.Diagnostics, test.wantError)
			}
			if test.wantError {
				if len(response.Diagnostics) != 1 {
					t.Fatalf("expected one validation error: %v", response.Diagnostics)
				}
				diagnostic, ok := response.Diagnostics[0].(diag.DiagnosticWithPath)
				if !ok || !diagnostic.Path().Equal(path.Root("port")) || !strings.Contains(diagnostic.Detail(), "slot:port") {
					t.Fatalf("expected port error explaining the required format: %v", response.Diagnostics)
				}
			}
		})
	}
}

func TestCableTestAction(t *testing.T) {
	for _, test := range []struct {
		name         string
		port         any
		status       int
		configured   bool
		wantError    bool
		wantCalls    int
		responseBody string
	}{
		{"success", "1:2", http.StatusOK, true, false, 1, `{"pair1Status":"OK"}`},
		{"debugLog removed", "1:2", http.StatusOK, true, false, 1, `{"debugLog":{"user":"admin"},"pair1Status":"OK"}`},
		{"empty response", "1:2", http.StatusNoContent, true, false, 1, ""},
		{"invalid response", "1:2", http.StatusOK, true, true, 1, "not JSON"},
		{"device error", "1:2", http.StatusBadRequest, true, true, 1, `{"errorMessage":"test failed"}`},
		{"missing port", nil, http.StatusOK, true, true, 0, ""},
		{"unknown port", tftypes.UnknownValue, http.StatusOK, true, true, 0, ""},
		{"empty port", "", http.StatusOK, true, true, 0, ""},
		{"blank port", "  ", http.StatusOK, true, true, 0, ""},
		{"slash separated port", "1/2", http.StatusOK, true, true, 0, ""},
		{"unconfigured", "1:2", http.StatusOK, false, true, 0, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.Method == http.MethodGet && request.URL.Path == "/v0/state/openapi" {
					if request.Header.Get("X-Auth-Token") != "test-token" {
						t.Error("version discovery must use the supplied token")
					}
					fmt.Fprint(writer, `{"application":"0.1.14.7"}`)
					return
				}
				if request.Method == http.MethodGet && request.URL.Path == "/v0/state/system" {
					fmt.Fprint(writer, `{"sysName":"7520-48YE-8CE-FabricEngine"}`)
					return
				}
				calls++
				if request.Method != http.MethodPost || request.URL.EscapedPath() != "/v0/operation/cable-test/ports/1:2/:start" {
					t.Errorf("unexpected request: %s %s", request.Method, request.URL.EscapedPath())
				}
				body, err := io.ReadAll(request.Body)
				if err != nil || len(body) != 0 {
					t.Errorf("expected empty request body, got %q, error %v", body, err)
				}
				if request.Header.Get("X-Auth-Token") != "test-token" {
					t.Error("missing authentication token")
				}
				writer.WriteHeader(test.status)
				fmt.Fprint(writer, test.responseBody)
			}))
			defer server.Close()
			instance := NewEthernetCableTestAction()
			var configureResponse action.ConfigureResponse
			var providerData any
			if test.configured {
				providerData = client.NewWithConfig(client.Config{Host: server.URL, Token: "test-token"})
			}
			configurable, ok := instance.(action.ActionWithConfigure)
			if !ok {
				t.Fatalf("%T does not implement action.ActionWithConfigure", instance)
			}
			configurable.Configure(ctx, action.ConfigureRequest{ProviderData: providerData}, &configureResponse)
			if configureResponse.Diagnostics.HasError() {
				t.Fatal(configureResponse.Diagnostics)
			}
			var schemaResponse action.SchemaResponse
			instance.Schema(ctx, action.SchemaRequest{}, &schemaResponse)
			var metadataResponse action.MetadataResponse
			instance.Metadata(ctx, action.MetadataRequest{ProviderTypeName: "fe"}, &metadataResponse)
			if metadataResponse.TypeName != "fe_ethernet_cable_test" {
				t.Fatal(metadataResponse.TypeName)
			}
			config := tfsdk.Config{
				Schema: schemaResponse.Schema,
				Raw: tftypes.NewValue(schemaResponse.Schema.Type().TerraformType(ctx), map[string]tftypes.Value{
					"port": tftypes.NewValue(tftypes.String, test.port),
				}),
			}
			var messages []string
			response := action.InvokeResponse{SendProgress: func(event action.InvokeProgressEvent) {
				messages = append(messages, event.Message)
			}}
			instance.Invoke(ctx, action.InvokeRequest{Config: config}, &response)
			if response.Diagnostics.HasError() != test.wantError || calls != test.wantCalls {
				t.Fatalf("diagnostics = %v, calls = %d; want error = %v, calls = %d", response.Diagnostics, calls, test.wantError, test.wantCalls)
			}
			if test.wantError {
				if len(messages) != 0 {
					t.Fatalf("failed actions must not emit success output: %v", messages)
				}
				return
			}
			if len(messages) != 1 || !strings.Contains(messages[0], "port 1:2") {
				t.Fatalf("expected one response message identifying the port: %v", messages)
			}
			if strings.Contains(messages[0], "debugLog") {
				t.Fatalf("debugLog must not be shown: %v", messages)
			}
			if test.responseBody != "" {
				// The debugLog fixture is removed; the rest is shown as sent.
				if want := strings.Replace(test.responseBody, `"debugLog":{"user":"admin"},`, "", 1); !strings.Contains(messages[0], want) {
					t.Fatalf("expected HTTP response body %q in action output: %v", test.responseBody, messages)
				}
			} else if !strings.Contains(messages[0], "no response body") {
				t.Fatalf("expected an empty response completion message: %v", messages)
			}
		})
	}
}
