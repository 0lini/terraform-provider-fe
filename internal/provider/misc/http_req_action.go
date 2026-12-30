// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package misc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
)

var (
	_ action.Action                   = (*httpReqAction)(nil)
	_ action.ActionWithConfigure      = (*httpReqAction)(nil)
	_ action.ActionWithValidateConfig = (*httpReqAction)(nil)
)

type httpReqAction struct{ client *client.Client }

func NewHTTPReqAction() action.Action {
	return &httpReqAction{}
}

func (a *httpReqAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_http_req"
}

func (a *httpReqAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Sends an HTTP request to the configured Fabric Engine device using the provider connection and authentication. Response output is hidden by default. Set show_out to true to display complete response bodies through Terraform action progress messages, including non-2xx responses, which also report an error. Enabled response output is not redacted and may contain sensitive device information. Changes are not tracked as managed resources and are not rolled back or undone on destroy. Requires Terraform 1.14 or later.",
		Attributes: map[string]schema.Attribute{
			"path": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Request path relative to the provider base_path, starting with /, for example /v0/operation/system/cli. Query parameters are allowed. Full URLs, fragments, and . or .. path segments are not allowed.",
			},
			"method": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "HTTP method: GET, POST, PUT, PATCH, or DELETE. Defaults to GET. Uses the provider client's existing retry policy; POST requests are not retried for transient HTTP failures.",
			},
			"body": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "JSON request body, for example using jsonencode. Omit to send no body. Objects, arrays, and JSON scalar values are supported. Use Terraform's sensitive() function, for example body = sensitive(jsonencode(local.payload)), to mark sensitive configuration values so Terraform hides them in normal CLI configuration displays when invoking the action. This does not redact response output when show_out is true.",
			},
			"show_out": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Display the full HTTP response in action progress output and include response details in request errors. Defaults to false, including when omitted. Setting this to true may expose credentials and other sensitive information in terminal output and CI logs, even when body is marked sensitive().",
			},
		},
	}
}

func (a *httpReqAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	a.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (a *httpReqAction) ValidateConfig(ctx context.Context, req action.ValidateConfigRequest, resp *action.ValidateConfigResponse) {
	var config struct {
		Path    types.String `tfsdk:"path"`
		Method  types.String `tfsdk:"method"`
		Body    types.String `tfsdk:"body"`
		ShowOut types.Bool   `tfsdk:"show_out"`
	}
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !config.Path.IsUnknown() {
		endpoint := config.Path.ValueString()
		if config.Path.IsNull() || strings.TrimSpace(endpoint) == "" {
			resp.Diagnostics.AddAttributeError(path.Root("path"), "Missing request path", "The path must be nonblank.")
		} else {
			if !validRequestPath(endpoint) {
				resp.Diagnostics.AddAttributeError(path.Root("path"), "Invalid request path", invalidRequestPath)
			}
		}
	}
	if !config.Method.IsNull() && !config.Method.IsUnknown() {
		switch strings.ToUpper(strings.TrimSpace(config.Method.ValueString())) {
		case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			resp.Diagnostics.AddAttributeError(path.Root("method"), "Invalid HTTP method", "Use GET, POST, PUT, PATCH, or DELETE.")
		}
	}
	if !config.Body.IsNull() && !config.Body.IsUnknown() && !json.Valid([]byte(config.Body.ValueString())) {
		resp.Diagnostics.AddAttributeError(path.Root("body"), "Invalid JSON body", "The body must contain valid JSON. Use jsonencode or omit body to send no body.")
	}
}

const invalidRequestPath = "Use a path starting with /, optionally including query parameters, without a host, URL scheme, fragment, or . and .. segments."

// validRequestPath reports whether endpoint is a path below the provider
// base_path: it starts with a single /, has no scheme, host or fragment, and no
// segment is . or .. (also when percent-encoded, as %2e or with %2f separators),
// which a server normalising the path would resolve outside base_path.
func validRequestPath(endpoint string) bool {
	parsed, err := url.Parse(endpoint)
	if err != nil || !strings.HasPrefix(endpoint, "/") || strings.HasPrefix(endpoint, "//") || parsed.IsAbs() || parsed.Host != "" || strings.Contains(endpoint, "#") {
		return false
	}
	for _, segment := range strings.Split(parsed.Path, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func (a *httpReqAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var config struct {
		Path    types.String `tfsdk:"path"`
		Method  types.String `tfsdk:"method"`
		Body    types.String `tfsdk:"body"`
		ShowOut types.Bool   `tfsdk:"show_out"`
	}
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.Path.IsNull() || config.Path.IsUnknown() || strings.TrimSpace(config.Path.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("path"), "Missing request path", "The path must be known and nonblank before invoking the action.")
		return
	}
	endpoint := config.Path.ValueString()
	if !validRequestPath(endpoint) {
		resp.Diagnostics.AddAttributeError(path.Root("path"), "Invalid request path", invalidRequestPath)
		return
	}
	if config.Method.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("method"), "Unknown HTTP method", "The method must be known before invoking the action.")
		return
	}
	method := http.MethodGet
	if !config.Method.IsNull() {
		method = strings.ToUpper(strings.TrimSpace(config.Method.ValueString()))
	}
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		resp.Diagnostics.AddAttributeError(path.Root("method"), "Invalid HTTP method", "Use GET, POST, PUT, PATCH, or DELETE.")
		return
	}
	if config.Body.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("body"), "Unknown request body", "The body must be known before invoking the action.")
		return
	}
	var body any
	if !config.Body.IsNull() {
		if !json.Valid([]byte(config.Body.ValueString())) {
			resp.Diagnostics.AddAttributeError(path.Root("body"), "Invalid JSON body", "The body must contain valid JSON. Use jsonencode or omit body to send no body.")
			return
		}
		body = json.RawMessage(config.Body.ValueString())
	}
	if !configure.Ready(a.client, &resp.Diagnostics) {
		return
	}
	var rawResponse []byte
	err := a.client.Do(ctx, method, endpoint, body, &rawResponse)
	if config.ShowOut.ValueBool() && resp.SendProgress != nil && (err == nil || rawResponse != nil) {
		message := "HTTP response:\n" + string(rawResponse)
		if len(rawResponse) == 0 {
			message = "HTTP response contained no body."
		}
		resp.SendProgress(action.InvokeProgressEvent{Message: message})
	}
	if err != nil {
		detail := "HTTP request failed. Response details are hidden because show_out is false."
		var apiError *client.APIError
		if errors.As(err, &apiError) {
			detail = fmt.Sprintf("HTTP request failed with status %d. Response details are hidden because show_out is false.", apiError.Status)
		}
		if config.ShowOut.ValueBool() {
			detail = err.Error()
		}
		resp.Diagnostics.AddError("Error sending HTTP request", detail)
	}
}
