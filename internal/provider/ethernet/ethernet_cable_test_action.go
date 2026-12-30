// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package ethernet

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
)

var (
	_ action.Action                   = (*ethernetcableTestAction)(nil)
	_ action.ActionWithConfigure      = (*ethernetcableTestAction)(nil)
	_ action.ActionWithValidateConfig = (*ethernetcableTestAction)(nil)
)

type ethernetcableTestAction struct{ client *client.Client }

func NewEthernetCableTestAction() action.Action {
	return &ethernetcableTestAction{}
}

func (a *ethernetcableTestAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ethernet_cable_test"
}

func (a *ethernetcableTestAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Starts a cable test on an existing Ethernet port. Supported on baseT/copper ports only. Running a test temporarily disrupts an active connection. Displays the HTTP response as action progress without storing it in Terraform state. Requires Terraform 1.14 or later.",
		Attributes: map[string]schema.Attribute{
			"port": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Device port identifier to test in numeric `slot:port` format, for example `1:2`. Slash-separated identifiers such as `1/2` are not permitted.",
			},
		},
	}
}

func (a *ethernetcableTestAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	a.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (a *ethernetcableTestAction) ValidateConfig(ctx context.Context, req action.ValidateConfigRequest, resp *action.ValidateConfigResponse) {
	var port types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("port"), &port)...)
	if resp.Diagnostics.HasError() || port.IsNull() || port.IsUnknown() {
		return
	}
	if !regexp.MustCompile(`^[0-9]+:[0-9]+$`).MatchString(port.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("port"), "Invalid cable test port", "The port must use numeric slot:port format, for example 1:2. Slash-separated identifiers such as 1/2 are not permitted.")
	}
}

func (a *ethernetcableTestAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var validationResponse action.ValidateConfigResponse
	a.ValidateConfig(ctx, action.ValidateConfigRequest(req), &validationResponse)
	resp.Diagnostics.Append(validationResponse.Diagnostics...)
	if resp.Diagnostics.HasError() {
		return
	}
	var config struct {
		Port types.String `tfsdk:"port"`
	}
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.Port.IsNull() || config.Port.IsUnknown() || strings.TrimSpace(config.Port.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("port"), "Missing port", "The port attribute must identify an Ethernet port before invoking the cable test.")
		return
	}
	if !configure.Ready(a.client, &resp.Diagnostics) {
		return
	}
	endpoint := "/v0/operation/cable-test/ports/" + url.PathEscape(config.Port.ValueString()) + "/:start"
	var result json.RawMessage
	if err := a.client.Do(ctx, http.MethodPost, endpoint, nil, &result); err != nil {
		resp.Diagnostics.AddError("Error running cable test", err.Error())
		return
	}
	if resp.SendProgress != nil {
		message := fmt.Sprintf("Cable test response for port %s", config.Port.ValueString())
		if len(result) > 0 {
			message += ":\n" + string(client.WithoutDebugLog(result))
		} else {
			message += ": request completed successfully with no response body."
		}
		resp.SendProgress(action.InvokeProgressEvent{Message: message})
	}
}
