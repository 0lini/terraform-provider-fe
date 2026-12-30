// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package misc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"terraform-provider-fe/internal/provider/client"
)

func TestCLIAction(t *testing.T) {
	for _, test := range []struct {
		name            string
		commands        any
		continuation    any
		showInOut       any
		status          int
		response        string
		maskedResponse  string
		shownResponse   string
		unconfigured    bool
		wantError       bool
		wantCalls       int
		validationError string
	}{
		{name: "success", commands: "show version\nshow sys-info", status: 200, response: `{"data":[{"statusCode":200,"output":"Fabric Engine version\n9.4.2"},{"statusCode":204}],"extra":"preserved"}`, wantCalls: 1},
		{name: "output masked when omitted", commands: "show version\nshow sys-info", status: 200, response: `{"data":[{"statusCode":200,"cliInput":"show version","cliOutput":"secret output"}],"metadata":{"succeeded":1}}`, maskedResponse: `{"data":[{"statusCode":200,"cliInput":"****","cliOutput":"****"}],"metadata":{"succeeded":1}}`, wantCalls: 1},
		{name: "output explicitly hidden", commands: "show version\nshow sys-info", showInOut: false, status: 200, response: `{"data":[{"statusCode":200,"cliInput":"secret command","cliOutput":"secret output"}]}`, maskedResponse: `{"data":[{"statusCode":200,"cliInput":"****","cliOutput":"****"}]}`, wantCalls: 1},
		{name: "debugLog removed when masked", commands: "show version\nshow sys-info", status: 200, response: `{"data":[{"statusCode":200,"cliInput":"show version","cliOutput":"out","debugLog":"user=admin"}],"debugLog":{"user":"admin","source":"192.0.2.1"},"metadata":{"succeeded":1}}`, maskedResponse: `{"data":[{"statusCode":200,"cliInput":"****","cliOutput":"****"}],"metadata":{"succeeded":1}}`, wantCalls: 1},
		{name: "debugLog removed when shown", commands: "show version\nshow sys-info", showInOut: true, status: 200, response: `{"data":[{"statusCode":200,"cliInput":"show version","cliOutput":"out","debugLog":"user=admin"}],"debugLog":{"user":"admin","source":"192.0.2.1"},"metadata":{"succeeded":1}}`, shownResponse: `{"data":[{"cliInput":"show version","cliOutput":"out","statusCode":200}],"metadata":{"succeeded":1}}`, wantCalls: 1},
		{name: "output enabled", commands: "show version\nshow sys-info", showInOut: true, status: 200, response: `{"data":[{"statusCode":200,"cliInput":"show version","cliOutput":"device output"}]}`, wantCalls: 1},
		{name: "output unknown", commands: "show version\nshow sys-info", showInOut: tftypes.UnknownValue, status: 200, response: `{"data":[{"statusCode":200,"cliInput":"secret command","cliOutput":"secret output"}]}`, maskedResponse: `{"data":[{"statusCode":200,"cliInput":"****","cliOutput":"****"}]}`, wantCalls: 1},
		{name: "failed output masked", commands: "show version\nshow sys-info", status: 200, response: `{"data":[{"statusCode":400,"cliInput":"show invalid-command","cliOutput":"secret error"}],"metadata":{"failed":1}}`, maskedResponse: `{"data":[{"statusCode":400,"cliInput":"****","cliOutput":"****"}],"metadata":{"failed":1}}`, wantError: true, wantCalls: 1},
		{name: "output enabled no content", commands: "show version\nshow sys-info", showInOut: true, status: 204, wantCalls: 1},
		{name: "output enabled command failure", commands: "show version\nshow sys-info", showInOut: true, status: 200, response: `{"data":[{"statusCode":400}],"metadata":{"failed":1}}`, wantError: true, wantCalls: 1},
		{name: "failure after blank lines", commands: "\r\nshow version\r\n \r\nshow sys-info\r\n", status: 200, response: `{"data":[{"statusCode":200},{"statusCode":400}]}`, wantError: true, wantCalls: 1},
		{name: "CRLF and blank lines", commands: "\r\nshow version\r\n \r\nshow sys-info\r\n", status: 200, response: `{}`, wantCalls: 1},
		{name: "no content", commands: "show version\nshow sys-info", status: 204, wantCalls: 1},
		{name: "continue after failure", commands: "show version\nshow sys-info", continuation: true, status: 207, response: `{"data":[{"statusCode":404},{"statusCode":200}],"metadata":{"failed":1}}`, wantError: true, wantCalls: 1},
		{name: "stop after failure", commands: "show version\nshow sys-info", continuation: false, status: 207, response: `{"data":[{"statusCode":400}],"metadata":{"failed":1,"skipped":1}}`, wantError: true, wantCalls: 1},
		{name: "metadata failure", commands: "show version\nshow sys-info", status: 200, response: `{"metadata":{"failed":1}}`, wantError: true, wantCalls: 1},
		{name: "HTTP error", commands: "show version\nshow sys-info", status: 400, response: `{}`, wantError: true, wantCalls: 1},
		{name: "POST not retried", commands: "show version\nshow sys-info", status: 503, response: `{}`, wantError: true, wantCalls: 1},
		{name: "malformed response", commands: "show version\nshow sys-info", status: 200, response: `not JSON`, wantError: true, wantCalls: 1},
		{name: "missing commands", wantError: true, validationError: "Missing CLI commands"},
		{name: "unknown commands", commands: tftypes.UnknownValue, wantError: true},
		{name: "empty commands", commands: "", wantError: true, validationError: "Missing CLI commands"},
		{name: "blank commands", commands: " \n\t\r\n", wantError: true, validationError: "Missing CLI commands"},
		{name: "unknown continuation", commands: "show version\nshow sys-info", continuation: tftypes.UnknownValue, wantError: true},
		{name: "unconfigured", commands: "show version\nshow sys-info", unconfigured: true, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.Method == http.MethodGet && request.URL.Path == "/v0/state/openapi" {
					fmt.Fprint(writer, `{"application":"0.1.14.7"}`)
					return
				}
				if request.Method == http.MethodGet && request.URL.Path == "/v0/state/system" {
					fmt.Fprint(writer, `{"sysName":"7520-48YE-8CE-FabricEngine"}`)
					return
				}
				calls++
				if request.Method != http.MethodPost || request.URL.Path != "/v0/operation/system/cli" {
					t.Errorf("unexpected request: %s %s", request.Method, request.URL)
				}
				wantContinuation := "false"
				if test.continuation == true {
					wantContinuation = "true"
				}
				if request.URL.Query().Get("continue_on_failure") != wantContinuation {
					t.Errorf("unexpected continuation query: %s", request.URL.RawQuery)
				}
				if request.Header.Get("X-Auth-Token") != "test-token" || request.Header.Get("Content-Type") != "application/json" {
					t.Error("missing authentication token or JSON content type")
				}
				var commands []string
				if err := json.NewDecoder(request.Body).Decode(&commands); err != nil {
					t.Error(err)
				}
				if !reflect.DeepEqual(commands, []string{"show version", "show sys-info"}) {
					t.Errorf("unexpected commands: %#v", commands)
				}
				writer.WriteHeader(test.status)
				if test.status != http.StatusNoContent {
					fmt.Fprint(writer, test.response)
				}
			}))
			defer server.Close()
			instance := NewCLIAction()
			var configureResponse action.ConfigureResponse
			var providerData any
			if !test.unconfigured {
				providerData = client.NewWithConfig(client.Config{Host: server.URL, Token: "test-token", Retries: 2})
			}
			configurable, ok := instance.(action.ActionWithConfigure)
			if !ok {
				t.Fatalf("%T does not implement ActionWithConfigure", instance)
			}
			configurable.Configure(ctx, action.ConfigureRequest{ProviderData: providerData}, &configureResponse)
			if configureResponse.Diagnostics.HasError() {
				t.Fatal(configureResponse.Diagnostics)
			}
			var schemaResponse action.SchemaResponse
			instance.Schema(ctx, action.SchemaRequest{}, &schemaResponse)
			var metadataResponse action.MetadataResponse
			instance.Metadata(ctx, action.MetadataRequest{ProviderTypeName: "fe"}, &metadataResponse)
			if metadataResponse.TypeName != "fe_cli" {
				t.Fatal(metadataResponse.TypeName)
			}
			config := tfsdk.Config{
				Schema: schemaResponse.Schema,
				Raw: tftypes.NewValue(schemaResponse.Schema.Type().TerraformType(ctx), map[string]tftypes.Value{
					"commands":            tftypes.NewValue(tftypes.String, test.commands),
					"continue_on_failure": tftypes.NewValue(tftypes.Bool, test.continuation),
					"show_in_out":         tftypes.NewValue(tftypes.Bool, test.showInOut),
				}),
			}
			validatable, ok := instance.(action.ActionWithValidateConfig)
			if !ok {
				t.Fatalf("%T does not implement ActionWithValidateConfig", instance)
			}
			var validationResponse action.ValidateConfigResponse
			validatable.ValidateConfig(ctx, action.ValidateConfigRequest{Config: config}, &validationResponse)
			if validationResponse.Diagnostics.HasError() != (test.validationError != "") || calls != 0 {
				t.Fatalf("validation diagnostics = %v, calls = %d", validationResponse.Diagnostics, calls)
			}
			if test.validationError != "" && validationResponse.Diagnostics[0].Summary() != test.validationError {
				t.Fatal(validationResponse.Diagnostics)
			}
			var progress []string
			response := action.InvokeResponse{SendProgress: func(event action.InvokeProgressEvent) {
				progress = append(progress, event.Message)
			}}
			instance.Invoke(ctx, action.InvokeRequest{Config: config}, &response)
			if response.Diagnostics.HasError() != test.wantError || calls != test.wantCalls {
				t.Fatalf("diagnostics = %v, calls = %d; want error = %t, calls = %d", response.Diagnostics, calls, test.wantError, test.wantCalls)
			}
			for _, diagnostic := range response.Diagnostics {
				if diagnostic.Summary() == "CLI command failed" {
					if _, hasPath := diagnostic.(diag.DiagnosticWithPath); hasPath {
						t.Fatal("command failure must not attach the sensitive commands expression")
					}
					if !strings.Contains(diagnostic.Detail(), "of commands)") {
						t.Fatal("command failure must identify the line within commands")
					}
					if test.name == "failure after blank lines" && !strings.Contains(diagnostic.Detail(), "CLI command 2 (line 4 of commands)") {
						t.Fatal(diagnostic.Detail())
					}
				}
			}
			var wantProgress []string
			if test.wantCalls > 0 && test.status >= 200 && test.status < 300 {
				if test.status == http.StatusNoContent {
					wantProgress = []string{"CLI request completed successfully with no response body."}
				} else if json.Valid([]byte(test.response)) {
					expected := test.response
					if test.shownResponse != "" {
						expected = test.shownResponse
					}
					if test.showInOut != true {
						if test.maskedResponse != "" {
							expected = test.maskedResponse
						}
						var response map[string]any
						if err := json.Unmarshal([]byte(expected), &response); err != nil {
							t.Fatal(err)
						}
						formatted, err := json.MarshalIndent(response, "", "  ")
						if err != nil {
							t.Fatal(err)
						}
						expected = string(formatted)
					}
					wantProgress = []string{"CLI response:\n" + expected}
				}
			}
			if !reflect.DeepEqual(progress, wantProgress) {
				t.Fatalf("progress = %#v, want %#v", progress, wantProgress)
			}
		})
	}
}
