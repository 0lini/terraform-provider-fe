// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package snmp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
)

var (
	_ resource.ResourceWithConfigure   = (*snmpGroupResource)(nil)
	_ resource.ResourceWithImportState = (*snmpGroupResource)(nil)
)

type snmpGroupResource struct{ client *client.Client }

// NewSnmpGroupResource constructs the fe_snmp_group resource.
func NewSnmpGroupResource() resource.Resource { return &snmpGroupResource{} }

type snmpGroupModel struct {
	Name          types.String `tfsdk:"name"`
	VrName        types.String `tfsdk:"vr_name"`
	SecurityLevel types.String `tfsdk:"security_level"`
	ReadView      types.String `tfsdk:"read_view"`
	WriteView     types.String `tfsdk:"write_view"`
	NotifyView    types.String `tfsdk:"notify_view"`
}

func (r *snmpGroupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_snmp_group"
}

func (r *snmpGroupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	view := func(access string) schema.StringAttribute {
		return schema.StringAttribute{
			Optional: true, Computed: true, Default: stringdefault.StaticString(""), PlanModifiers: replace,
			MarkdownDescription: "Existing view with the objects the group can " + access + ", for example `root`. Defaults to none.",
			Validators:          []validator.String{stringvalidator.Any(stringvalidator.OneOf(""), stringvalidator.All(name(32)...))},
		}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages one SNMPv3 group: which views its users can access, and the security level they need. " +
			"The API cannot change a group, so every change replaces it. Views can only be created on the CLI.\n\n" +
			"The switch deletes all security levels of a group together. Use a separate group for each security level; the resource does " +
			"not adopt or extend an existing group such as `initial`.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Required: true, PlanModifiers: replace, MarkdownDescription: "Name of the group, 1 to 32 characters. It must not exist yet in the VRF.",
				Validators: append(name(32), stringvalidator.RegexMatches(regexp.MustCompile(`^[^/]*$`), "must not contain /, because the API cannot delete such a group")),
			},
			"vr_name": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString(defaultVRF), PlanModifiers: replace, Validators: name(32),
				MarkdownDescription: "VRF of the group. For the default `GlobalRouter`, the switch also adds entries for its management VRFs.",
			},
			"security_level": schema.StringAttribute{
				Required: true, PlanModifiers: replace,
				MarkdownDescription: "Security the users need: `NO_AUTH_NO_PRIV`, `AUTH_NO_PRIV` (authentication) or `AUTH_PRIV` (authentication and encryption).",
				Validators:          []validator.String{stringvalidator.OneOf("NO_AUTH_NO_PRIV", "AUTH_NO_PRIV", "AUTH_PRIV")},
			},
			"read_view":   view("read"),
			"write_view":  view("write"),
			"notify_view": view("send notifications for"),
		},
	}
}

func (r *snmpGroupResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

// find returns the group, or nil when it does not exist. It fails for a group
// with other entries, such as a second security level or access for
// communities: the switch would delete them together with the group.
func (r *snmpGroupResource) find(ctx context.Context, name, vrf string) (*snmpGroupModel, error) {
	settings, err := readSNMP(ctx, r.client)
	if err != nil {
		return nil, err
	}
	var found *snmpGroupModel
	for _, group := range settings.Groups {
		// The switch adds empty entries when a community uses the group.
		if group.GroupName != name || group.VrName != vrf || group.Model != "3" && group.ReadViewName+group.WriteViewName+group.NotifyViewName == "" {
			continue
		}
		if found != nil || group.Model != "3" {
			return nil, fmt.Errorf("group %q in VRF %q has more than one security model or level, which fe_snmp_group does not support", name, vrf)
		}
		found = &snmpGroupModel{
			Name: types.StringValue(name), VrName: types.StringValue(vrf), SecurityLevel: types.StringValue(group.SecurityLevel),
			ReadView: types.StringValue(group.ReadViewName), WriteView: types.StringValue(group.WriteViewName), NotifyView: types.StringValue(group.NotifyViewName),
		}
	}
	return found, nil
}

func (r *snmpGroupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan snmpGroupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	body := snmpGroup{
		GroupName: plan.Name.ValueString(), VrName: plan.VrName.ValueString(), SecurityLevel: plan.SecurityLevel.ValueString(),
		ReadViewName: plan.ReadView.ValueString(), WriteViewName: plan.WriteView.ValueString(), NotifyViewName: plan.NotifyView.ValueString(),
	}
	existing, err := r.find(ctx, body.GroupName, body.VrName)
	if err == nil && existing != nil { // the switch would add a second security level
		err = fmt.Errorf("group %q already exists in VRF %q. Import it with: terraform import fe_snmp_group.<name> %s/%s", body.GroupName, body.VrName, body.GroupName, body.VrName)
	}
	if err == nil {
		err = r.client.Do(ctx, http.MethodPost, snmpPath+"/group", body, nil)
	}
	if err != nil {
		resp.Diagnostics.AddError("Error creating fe_snmp_group", err.Error())
		return
	}
	group, err := r.find(ctx, body.GroupName, body.VrName)
	if err == nil && group == nil {
		err = fmt.Errorf("the switch does not report group %q in VRF %q", body.GroupName, body.VrName)
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading fe_snmp_group after create", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, group)...)
}

func (r *snmpGroupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state snmpGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	group, err := r.find(ctx, state.Name.ValueString(), state.VrName.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Error reading fe_snmp_group", err.Error())
		return
	}
	if group == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, group)...)
}

// Update is never called: every attribute requires a replacement.
func (r *snmpGroupResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Unexpected update of fe_snmp_group", "Every change of a group must replace it. This is a bug in the provider.")
}

func (r *snmpGroupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state snmpGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	// A missing group gives HTTP 422, not 404: look first.
	group, err := r.find(ctx, state.Name.ValueString(), state.VrName.ValueString())
	if err == nil && group != nil {
		err = r.client.Do(ctx, http.MethodDelete, snmpPath+"/group/"+url.PathEscape(state.Name.ValueString())+"/vr/"+url.PathEscape(state.VrName.ValueString()), nil, nil)
	}
	if err != nil {
		resp.Diagnostics.AddError("Error deleting fe_snmp_group", err.Error())
	}
}

func (r *snmpGroupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	name, vrf, found := strings.Cut(req.ID, "/")
	if !found {
		vrf = defaultVRF
	}
	if name == "" || vrf == "" || strings.Contains(vrf, "/") {
		resp.Diagnostics.AddError("Invalid SNMP group import ID",
			"The import ID must be the group name, or group name/VRF for other VRFs than GlobalRouter. Example: terraform import fe_snmp_group.monitoring monitoring")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &snmpGroupModel{Name: types.StringValue(name), VrName: types.StringValue(vrf)})...)
}
