// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package misc

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"terraform-provider-fe/internal/provider/client"
)

func TestHTTPReqAction(t *testing.T) {
	for _, test := range []struct {
		name            string
		path            any
		method          any
		body            any
		showOut         any
		status          int
		response        string
		wantMethod      string
		wantBody        string
		wantCalls       int
		wantError       bool
		unconfigured    bool
		noProgress      bool
		validationError string
	}{
		{name: "dots inside a segment", path: "/v0/a..b/...?q=..", status: 200, response: `{}`, wantMethod: "GET", wantCalls: 1},
		{name: "default GET", path: "/v0/test?limit=2", status: 200, response: `{"result":"ok"}`, wantMethod: "GET", wantCalls: 1},
		{name: "output explicitly hidden", path: "/v0/test?limit=2", showOut: false, status: 200, response: `{"secret":"private-response"}`, wantMethod: "GET", wantCalls: 1},
		{name: "output unknown", path: "/v0/test?limit=2", showOut: tftypes.UnknownValue, status: 200, response: `{"secret":"private-response"}`, wantMethod: "GET", wantCalls: 1},
		{name: "output enabled", path: "/v0/test?limit=2", showOut: true, status: 200, response: `{"result":"ok"}`, wantMethod: "GET", wantCalls: 1},
		{name: "output enabled text", path: "/v0/test?limit=2", showOut: true, status: 200, response: "device output", wantMethod: "GET", wantCalls: 1},
		{name: "output enabled no content", path: "/v0/test?limit=2", showOut: true, status: 204, wantMethod: "GET", wantCalls: 1},
		{name: "output enabled error", path: "/v0/test?limit=2", showOut: true, status: 400, response: `{"secret":"private-response"}`, wantMethod: "GET", wantCalls: 1, wantError: true},
		{name: "error details hidden", path: "/v0/test?limit=2", status: 400, response: `{"secret":"private-response"}`, wantMethod: "GET", wantCalls: 1, wantError: true},
		{name: "POST JSON body", path: "/v0/test?limit=2", method: "POST", body: `{"value":9007199254740993}`, status: 200, response: `{"result":"ok"}`, wantMethod: "POST", wantBody: `{"value":9007199254740993}`, wantCalls: 1},
		{name: "GET text response", path: "/v0/test?limit=2", method: "get", status: 200, response: "device output\nsecond line", wantMethod: "GET", wantCalls: 1},
		{name: "PUT array", path: "/v0/test?limit=2", method: "PUT", body: `["one","two"]`, status: 200, response: `[]`, wantMethod: "PUT", wantBody: `["one","two"]`, wantCalls: 1},
		{name: "PATCH scalar", path: "/v0/test?limit=2", method: "PATCH", body: `true`, status: 200, response: `true`, wantMethod: "PATCH", wantBody: `true`, wantCalls: 1},
		{name: "DELETE no content", path: "/v0/test?limit=2", method: "DELETE", status: 204, wantMethod: "DELETE", wantCalls: 1},
		{name: "HTTP error body", path: "/v0/test?limit=2", status: 400, response: `{"message":"failed","details":"complete response"}`, wantMethod: "GET", wantCalls: 1, wantError: true},
		{name: "POST not retried", path: "/v0/test?limit=2", method: "POST", status: 503, response: "unavailable", wantMethod: "POST", wantCalls: 1, wantError: true},
		{name: "no progress callback", path: "/v0/test?limit=2", showOut: true, status: 200, response: `{}`, wantMethod: "GET", wantCalls: 1, noProgress: true},
		{name: "missing path", wantError: true, validationError: "Missing request path"},
		{name: "unknown path", path: tftypes.UnknownValue, wantError: true},
		{name: "empty path", path: "", wantError: true, validationError: "Missing request path"},
		{name: "blank path", path: " ", wantError: true, validationError: "Missing request path"},
		{name: "absolute URL", path: "https://example.com/v0/test", wantError: true, validationError: "Invalid request path"},
		{name: "host reference", path: "//example.com/v0/test", wantError: true, validationError: "Invalid request path"},
		{name: "relative path", path: "v0/test", wantError: true, validationError: "Invalid request path"},
		{name: "fragment", path: "/v0/test#fragment", wantError: true, validationError: "Invalid request path"},
		{name: "invalid URL encoding", path: "/v0/%ZZ", wantError: true, validationError: "Invalid request path"},
		{name: "parent segment", path: "/../../v0/state/system", wantError: true, validationError: "Invalid request path"},
		{name: "trailing parent segment", path: "/v0/state/..", wantError: true, validationError: "Invalid request path"},
		{name: "current segment", path: "/v0/./state", wantError: true, validationError: "Invalid request path"},
		{name: "encoded parent segment", path: "/%2e%2E/v0/state/system", wantError: true, validationError: "Invalid request path"},
		{name: "encoded separators", path: "/..%2f..%2fv0", wantError: true, validationError: "Invalid request path"},
		{name: "unknown method", path: "/v0/test", method: tftypes.UnknownValue, wantError: true},
		{name: "unsupported method", path: "/v0/test", method: "TRACE", wantError: true, validationError: "Invalid HTTP method"},
		{name: "invalid JSON", path: "/v0/test", body: `{`, wantError: true, validationError: "Invalid JSON body"},
		{name: "unknown body", path: "/v0/test", body: tftypes.UnknownValue, wantError: true},
		{name: "unconfigured", path: "/v0/test", unconfigured: true, wantError: true},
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
				if request.Method != test.wantMethod || request.URL.RequestURI() != test.path {
					t.Errorf("unexpected request: %s %s", request.Method, request.URL)
				}
				if request.Header.Get("X-Auth-Token") != "test-token" {
					t.Error("missing authentication token")
				}
				body, err := io.ReadAll(request.Body)
				if err != nil || string(body) != test.wantBody {
					t.Errorf("body = %s, error = %v; want %s", body, err, test.wantBody)
				}
				if test.body != nil && request.Header.Get("Content-Type") != "application/json" {
					t.Error("missing JSON content type")
				}
				writer.WriteHeader(test.status)
				if test.status != http.StatusNoContent {
					fmt.Fprint(writer, test.response)
				}
			}))
			defer server.Close()
			instance := NewHTTPReqAction()
			var providerData any
			if !test.unconfigured {
				providerData = client.NewWithConfig(client.Config{Host: server.URL, Token: "test-token", Retries: 2})
			}
			var configureResponse action.ConfigureResponse
			configurable, ok := instance.(action.ActionWithConfigure)
			if !ok {
				t.Fatalf("%T does not implement ActionWithConfigure", instance)
			}
			configurable.Configure(ctx, action.ConfigureRequest{ProviderData: providerData}, &configureResponse)
			if configureResponse.Diagnostics.HasError() {
				t.Fatal(configureResponse.Diagnostics)
			}
			var metadataResponse action.MetadataResponse
			instance.Metadata(ctx, action.MetadataRequest{ProviderTypeName: "fe"}, &metadataResponse)
			if metadataResponse.TypeName != "fe_http_req" {
				t.Fatal(metadataResponse.TypeName)
			}
			var schemaResponse action.SchemaResponse
			instance.Schema(ctx, action.SchemaRequest{}, &schemaResponse)
			config := tfsdk.Config{
				Schema: schemaResponse.Schema,
				Raw: tftypes.NewValue(schemaResponse.Schema.Type().TerraformType(ctx), map[string]tftypes.Value{
					"path":     tftypes.NewValue(tftypes.String, test.path),
					"method":   tftypes.NewValue(tftypes.String, test.method),
					"body":     tftypes.NewValue(tftypes.String, test.body),
					"show_out": tftypes.NewValue(tftypes.Bool, test.showOut),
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
			var response action.InvokeResponse
			if !test.noProgress {
				response.SendProgress = func(event action.InvokeProgressEvent) {
					progress = append(progress, event.Message)
				}
			}
			instance.Invoke(ctx, action.InvokeRequest{Config: config}, &response)
			if response.Diagnostics.HasError() != test.wantError || calls != test.wantCalls {
				t.Fatalf("diagnostics = %v, calls = %d; want error = %t, calls = %d", response.Diagnostics, calls, test.wantError, test.wantCalls)
			}
			var wantProgress []string
			if test.showOut == true && test.wantCalls > 0 && !test.noProgress {
				message := "HTTP response:\n" + test.response
				if test.response == "" {
					message = "HTTP response contained no body."
				}
				wantProgress = []string{message}
			}
			if !reflect.DeepEqual(progress, wantProgress) {
				t.Fatalf("progress = %#v, want %#v", progress, wantProgress)
			}
			if test.name == "error details hidden" {
				for _, diagnostic := range response.Diagnostics {
					if strings.Contains(diagnostic.Detail(), "private-response") || !strings.Contains(diagnostic.Detail(), "status 400") {
						t.Fatalf("error must report the HTTP status without response content: %s", diagnostic.Detail())
					}
				}
			}
		})
	}
}
