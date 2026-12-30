// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package ethernet

import (
	"context"
	"net/http"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
)

var (
	_ action.Action              = (*ethernetInterfaceSpeedSetAction)(nil)
	_ action.ActionWithConfigure = (*ethernetInterfaceSpeedSetAction)(nil)
)

type ethernetInterfaceSpeedSetAction struct{ client *client.Client }

// speedSetPortPattern accepts only physical Ethernet ports, slot:port with an
// optional channel, which are the only ports with a dual-speed transceiver or
// a VIM. It is an allowlist: the port is a path segment below
// /v0/configuration/ports, where other names address other objects, such as
// "global" (the device-wide port settings) or "..".
var speedSetPortPattern = regexp.MustCompile(`^[0-9]{1,3}:[0-9]{1,3}(:[0-9]{1,2})?$`)

const speedSetPortMessage = "Use a physical port identifier in slot:port or slot:port:channel format, such as 1:2, not CLI-style identifiers such as 1/2."

func NewEthernetInterfaceSpeedSetAction() action.Action {
	return &ethernetInterfaceSpeedSetAction{}
}

func (a *ethernetInterfaceSpeedSetAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ethernet_interface_speed_set"
}

func (a *ethernetInterfaceSpeedSetAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Sets the speed of a dual-speed transceiver, a group of VIM ports, or all VIM ports. Disables auto-negotiation on the selected port before setting speed, then reads the port configuration. If setting speed fails, attempts to re-enable auto-negotiation on the selected port and reports any recovery failure. Auto-negotiation remains disabled after a successful speed change, even if the subsequent read fails. AUTO affects all VIM ports regardless of the scope flag. Requires Terraform 1.14 or later.",
		Attributes: map[string]schema.Attribute{
			"vim_group_speed_only": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Optional VIM operation scope: false sets the speed on all VIM ports; true sets the speed on the selected port's VIM group. For example, selecting CLI port 1/2 (configured here as `1:2`) targets group 1, including ports 1/1, 1/2, 1/3, and so on. Omit for dual-speed transceivers; when omitted, the flag is not sent and the device determines the scope. AUTO affects all VIM ports regardless of this flag.",
			},
			"port": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Device port identifier for the target dual-speed transceiver or VIM, in `slot:port` or `slot:port:channel` format, for example `1:2` (not the CLI-style `1/2`).",
				Validators: []validator.String{
					stringvalidator.RegexMatches(speedSetPortPattern, speedSetPortMessage),
				},
			},
			"speed": schema.StringAttribute{
				Required:            true,
				Description:         "Available speed values (in Mbps/Gbps) that can be set on the device when auto-negotiation is\ndisabled (autoNegotiationEnabled is set to false). Capabilities vary per port type and per platform.\nThe \"AUTO\" value will be returned only in GET operations for those ports that are part of a \nVIM and where the VIM Speed is automatically set. Fabric Engine (VOSS) does not support speed\nvalues of 50G and allows this attribute to be configured only for dual speed transceivers or for VIM ports.\nIf VIM speed is intended to be set, for VIM-4YE only values 10G, 25G and AUTO can be used,\nwhile for VIM-6YE only 1G, 10G, 25G and AUTO are supported.\n",
				MarkdownDescription: "Available speed values (in Mbps/Gbps) that can be set on the device when auto-negotiation is\ndisabled (autoNegotiationEnabled is set to false). Capabilities vary per port type and per platform.\nThe \"AUTO\" value will be returned only in GET operations for those ports that are part of a \nVIM and where the VIM Speed is automatically set. Fabric Engine (VOSS) does not support speed\nvalues of 50G and allows this attribute to be configured only for dual speed transceivers or for VIM ports.\nIf VIM speed is intended to be set, for VIM-4YE only values 10G, 25G and AUTO can be used,\nwhile for VIM-6YE only 1G, 10G, 25G and AUTO are supported.\n",
				Validators: []validator.String{
					stringvalidator.OneOf(
						"0M",
						"10M",
						"100M",
						"1G",
						"2.5G",
						"5G",
						"10G",
						"20G",
						"25G",
						"40G",
						"50G",
						"100G",
						"400G",
						"AUTO",
					),
				},
			},
		},
	}
}

func (a *ethernetInterfaceSpeedSetAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	a.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (a *ethernetInterfaceSpeedSetAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var config struct {
		Port              types.String `tfsdk:"port"`
		Speed             types.String `tfsdk:"speed"`
		VimGroupSpeedOnly types.Bool   `tfsdk:"vim_group_speed_only"`
	}
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.Port.IsNull() || config.Port.IsUnknown() || strings.TrimSpace(config.Port.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("port"), "Missing port", "The port attribute must identify an Ethernet port with a dual-speed transceiver or on the target VIM.")
		return
	}
	// Checked again here: Invoke must not rely on validation having run.
	if !speedSetPortPattern.MatchString(config.Port.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("port"), "Invalid port", speedSetPortMessage)
		return
	}
	if config.Speed.IsNull() || config.Speed.IsUnknown() || strings.TrimSpace(config.Speed.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("speed"), "Missing speed", "The speed attribute must be known and non-empty before invoking the action.")
		return
	}
	if config.VimGroupSpeedOnly.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("vim_group_speed_only"), "Unknown VIM speed scope", "vim_group_speed_only must be a known boolean when provided: false for all VIM ports or true for the selected port's VIM group. Omit it for dual-speed transceivers.")
		return
	}
	if !configure.Ready(a.client, &resp.Diagnostics) {
		return
	}
	endpoint := ethernetPortPath(config.Port, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := a.client.Do(ctx, http.MethodPatch, endpoint, map[string]any{"autoNegotiationEnabled": false}, nil); err != nil {
		resp.Diagnostics.AddError("Error disabling Ethernet auto-negotiation", err.Error())
		return
	}
	body := map[string]any{"speed": config.Speed.ValueString()}
	if !config.VimGroupSpeedOnly.IsNull() {
		body["vimGroupSpeedOnly"] = config.VimGroupSpeedOnly.ValueBool()
	}
	if err := a.client.Do(ctx, http.MethodPatch, endpoint, body, nil); err != nil {
		resp.Diagnostics.AddError("Error setting VIM speed", err.Error())
		if recoveryErr := a.client.Do(ctx, http.MethodPatch, endpoint, map[string]any{"autoNegotiationEnabled": true}, nil); recoveryErr != nil {
			resp.Diagnostics.AddError("Error re-enabling Ethernet auto-negotiation", "Setting speed failed, and auto-negotiation could not be re-enabled on the selected port. "+recoveryErr.Error())
		}
		return
	}
	var port map[string]any
	if err := a.client.Do(ctx, http.MethodGet, endpoint, nil, &port); err != nil {
		resp.Diagnostics.AddError("Error reading Ethernet port after setting speed", err.Error())
	}
}
