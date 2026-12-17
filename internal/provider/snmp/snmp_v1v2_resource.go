// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package snmp

import (
	"context"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
)

var (
	_ resource.ResourceWithConfigure      = (*snmpV1V2Resource)(nil)
	_ resource.ResourceWithImportState    = (*snmpV1V2Resource)(nil)
	_ resource.ResourceWithModifyPlan     = (*snmpV1V2Resource)(nil)
	_ resource.ResourceWithValidateConfig = (*snmpV1V2Resource)(nil)
)

type snmpV1V2Resource struct{ client *client.Client }

// NewSnmpV1V2Resource constructs the fe_snmp_v1v2 resource.
func NewSnmpV1V2Resource() resource.Resource { return &snmpV1V2Resource{} }

type snmpV1V2Model struct {
	Communities   types.Map `tfsdk:"communities"`
	TrapReceivers types.Map `tfsdk:"trap_receivers"`
}

type communityModel struct {
	Community    types.String `tfsdk:"community"`
	GroupName    types.String `tfsdk:"group_name"`
	SecurityName types.String `tfsdk:"security_name"`
	VrName       types.String `tfsdk:"vr_name"`
}

type trapReceiverModel struct {
	SecurityName types.String `tfsdk:"security_name"`
	Version      types.String `tfsdk:"version"`
	Inform       types.Bool   `tfsdk:"inform"`
}

const versionV1 = "v1"

const replacesAll = "**The resource manages all entries.** The switch can only replace them together, so entries that are not in the " +
	"configuration are removed. The first plan warns about entries it will remove. Declare at most one of these resources per switch.\n\n"

func (r *snmpV1V2Resource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_snmp_v1v2"
}

const receiversDescription = "All trap receivers, keyed by IPv4 address and UDP port, for example `192.0.2.10:162`. Use `{}` for none. " +
	"The switch does not allow the same receiver in both `fe_snmp_v1v2` and `fe_snmp_v3`."

func trapInform() schema.BoolAttribute {
	return schema.BoolAttribute{
		Optional: true, Computed: true, Default: booldefault.StaticBool(false),
		MarkdownDescription: "Whether to send informs, which the receiver confirms, instead of traps. Defaults to `false`.",
	}
}

func (r *snmpV1V2Resource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	text := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Required: true, MarkdownDescription: description, Validators: name(32)}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages SNMPv1 and SNMPv2c: communities and trap receivers. Communities are sent unencrypted; prefer " +
			"`fe_snmp_v3` where possible.\n\n" + replacesAll +
			"A switch with factory settings has the communities `public` (read) and `private` (write). This resource removes them, also " +
			"with `communities = {}`.\n\n" +
			"The switch has one setting that enables SNMP for all versions: set it with `enabled` of `fe_snmp_settings`. This resource " +
			"does not change it.\n\n" +
			"**Destroy removes all communities and trap receivers.** It does not disable SNMP. The communities are stored in the Terraform state.",
		Attributes: map[string]schema.Attribute{
			"communities": schema.MapNestedAttribute{
				Required: true,
				MarkdownDescription: "All communities, keyed by their index on the switch (1 to 26 characters). Use `{}` for none. The switch adds " +
					"entries for its management VRFs to communities of the `GlobalRouter`; they are not shown.",
				Validators: []validator.Map{mapvalidator.KeysAre(name(26)...)},
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"community": schema.StringAttribute{
						Required: true, Sensitive: true, MarkdownDescription: "The community string, 1 to 32 characters without white space, `?`, `@` and `::`. Each must be different.",
						Validators: []validator.String{secretValidator{min: 1, isCommunity: true}},
					},
					"group_name": text("SNMP group that defines the access: `readgrp` (read) and `v1v2grp` (read and write) exist by default."),
					"security_name": text("Security name that maps the community to the group. Use `readview` with `readgrp` and `initialview` with " +
						"`v1v2grp`, or a new name."),
					"vr_name": schema.StringAttribute{
						Optional: true, Computed: true, Default: stringdefault.StaticString(defaultVRF), Validators: name(32),
						MarkdownDescription: "VRF the community gives access to. Defaults to `GlobalRouter`.",
					},
				}},
			},
			"trap_receivers": schema.MapNestedAttribute{
				Required: true, MarkdownDescription: receiversDescription,
				Validators: []validator.Map{mapvalidator.KeysAre(receiverValidator{})},
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"security_name": text("The `security_name` of one of the `communities`. The traps are sent with its community string, if its group has a notify view."),
					"version": schema.StringAttribute{
						Required: true, MarkdownDescription: "SNMP version of the traps: `v1` or `v2c`.", Validators: []validator.String{stringvalidator.OneOf(versionV1, "v2c")},
					},
					"inform": trapInform(),
				}},
			},
		},
	}
}

func (r *snmpV1V2Resource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (r *snmpV1V2Resource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config snmpV1V2Model
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || config.TrapReceivers.IsUnknown() {
		return
	}
	names, allKnown := map[string]bool{}, !config.Communities.IsUnknown()
	for _, value := range config.Communities.Elements() {
		object, ok := value.(types.Object)
		securityName, isString := object.Attributes()["security_name"].(types.String)
		if !ok || object.IsUnknown() || !isString || securityName.IsUnknown() {
			allKnown = false
			continue
		}
		names[securityName.ValueString()] = true
	}
	for key, value := range config.TrapReceivers.Elements() {
		object, ok := value.(types.Object)
		if !ok || object.IsUnknown() {
			continue
		}
		receiver := path.Root("trap_receivers").AtMapKey(key)
		version, _ := object.Attributes()["version"].(types.String)
		inform, _ := object.Attributes()["inform"].(types.Bool)
		if version.ValueString() == versionV1 && inform.ValueBool() {
			resp.Diagnostics.AddAttributeError(receiver.AtName("inform"), "Informs are not available in SNMPv1", "Use version v2c for informs.")
		}
		// The switch accepts other names, but never sends a trap then.
		name, _ := object.Attributes()["security_name"].(types.String)
		if allKnown && !name.IsUnknown() && !names[name.ValueString()] {
			resp.Diagnostics.AddAttributeError(receiver.AtName("security_name"), "Unknown security name",
				"No entry of communities has the security_name "+name.ValueString()+", so the switch would not send traps.")
		}
	}
}

func (r *snmpV1V2Resource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || !req.State.Raw.IsNull() || r.client == nil {
		return
	}
	var plan snmpV1V2Model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || plan.Communities.IsUnknown() || plan.TrapReceivers.IsUnknown() {
		return
	}
	settings, err := readSNMP(ctx, r.client)
	if err != nil {
		resp.Diagnostics.AddError("Error reading the SNMP settings during planning", err.Error())
		return
	}
	removed := map[string][]string{}
	for _, entry := range settings.V1V2.Access {
		if _, keep := plan.Communities.Elements()[entry.Index]; !keep {
			removed["communities (index)"] = append(removed["communities (index)"], entry.Index)
		}
	}
	for _, entry := range settings.V1V2.TrapReceiver {
		if _, keep := plan.TrapReceivers.Elements()[receiverKey(entry)]; !keep {
			removed["trap receivers"] = append(removed["trap receivers"], receiverKey(entry))
		}
	}
	warnRemoved(&resp.Diagnostics, "fe_snmp_v1v2", removed)
}

func (r *snmpV1V2Resource) read(ctx context.Context, diagnostics *diag.Diagnostics) (model snmpV1V2Model, err error) {
	settings, err := readSNMP(ctx, r.client)
	if err != nil {
		return model, err
	}
	communities, receivers := map[string]communityModel{}, map[string]trapReceiverModel{}
	for _, entry := range settings.V1V2.Access {
		communities[entry.Index] = communityModel{
			Community: types.StringValue(entry.Community), GroupName: types.StringValue(entry.GroupName),
			SecurityName: types.StringValue(entry.SecurityName), VrName: types.StringValue(entry.VrName),
		}
	}
	for _, entry := range settings.V1V2.TrapReceiver {
		receivers[receiverKey(entry)] = trapReceiverModel{
			SecurityName: types.StringValue(entry.Name), Version: types.StringValue(entry.Version), Inform: types.BoolPointerValue(entry.Inform),
		}
	}
	model.Communities = toMap(ctx, r, "communities", communities, diagnostics)
	model.TrapReceivers = toMap(ctx, r, "trap_receivers", receivers, diagnostics)
	return model, nil
}

// toMap converts entries to the map type of an attribute.
func toMap[T any](ctx context.Context, r resource.Resource, name string, entries map[string]T, diagnostics *diag.Diagnostics) types.Map {
	var response resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &response)
	attribute, ok := response.Schema.Attributes[name].(schema.MapNestedAttribute)
	if !ok {
		diagnostics.AddError("Invalid schema", name+" is not a map. This is a bug in the provider.")
		return types.Map{}
	}
	result, converted := types.MapValueFrom(ctx, attribute.NestedObject.Type(), entries)
	diagnostics.Append(converted...)
	return result
}

func (r *snmpV1V2Resource) write(ctx context.Context, plan snmpV1V2Model, diagnostics *diag.Diagnostics) (snmpV1V2Model, error) {
	var communities map[string]communityModel
	var receivers map[string]trapReceiverModel
	diagnostics.Append(plan.Communities.ElementsAs(ctx, &communities, false)...)
	diagnostics.Append(plan.TrapReceivers.ElementsAs(ctx, &receivers, false)...)
	if diagnostics.HasError() {
		return plan, nil
	}
	body := snmpV1V2{Access: []snmpCommunity{}, TrapReceiver: []snmpTrap{}}
	for index, entry := range communities {
		body.Access = append(body.Access, snmpCommunity{
			Index: index, Community: entry.Community.ValueString(), GroupName: entry.GroupName.ValueString(),
			SecurityName: entry.SecurityName.ValueString(), VrName: entry.VrName.ValueString(),
		})
	}
	for key, entry := range receivers {
		receiver := snmpTrap{Name: entry.SecurityName.ValueString(), Version: entry.Version.ValueString()}
		if receiver.Version != versionV1 {
			receiver.Inform = entry.Inform.ValueBoolPointer()
		}
		body.TrapReceiver = append(body.TrapReceiver, setReceiver(receiver, key))
	}
	if err := r.put(ctx, body); err != nil {
		return plan, err
	}
	return r.read(ctx, diagnostics)
}

// put replaces the communities and trap receivers. It sends the value of
// enable the switch has, because the switch uses it for all SNMP versions.
func (r *snmpV1V2Resource) put(ctx context.Context, body snmpV1V2) error {
	defer lock(r.client)()
	settings, err := readSNMP(ctx, r.client)
	if err != nil {
		return err
	}
	body.Enable = settings.V1V2.Enable
	return r.client.Do(ctx, http.MethodPut, snmpPath+"/v1v2", body, nil)
}

func (r *snmpV1V2Resource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan snmpV1V2Model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	model, err := r.write(ctx, plan, &resp.Diagnostics)
	if err != nil {
		resp.Diagnostics.AddError("Error creating fe_snmp_v1v2", err.Error())
	}
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
	}
}

func (r *snmpV1V2Resource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	model, err := r.read(ctx, &resp.Diagnostics)
	if err != nil {
		resp.Diagnostics.AddError("Error reading fe_snmp_v1v2", err.Error())
	}
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
	}
}

func (r *snmpV1V2Resource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan snmpV1V2Model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	model, err := r.write(ctx, plan, &resp.Diagnostics)
	if err != nil {
		resp.Diagnostics.AddError("Error updating fe_snmp_v1v2", err.Error())
	}
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
	}
}

// Delete removes the communities and trap receivers. SNMP stays enabled or
// disabled as it is.
func (r *snmpV1V2Resource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if err := r.put(ctx, snmpV1V2{Access: []snmpCommunity{}, TrapReceiver: []snmpTrap{}}); err != nil {
		resp.Diagnostics.AddError("Error deleting fe_snmp_v1v2", err.Error())
	}
}

func (r *snmpV1V2Resource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !importGlobal(req, resp, "fe_snmp_v1v2") {
		return
	}
	empty := snmpV1V2Model{
		Communities:   toMap(ctx, r, "communities", map[string]communityModel{}, &resp.Diagnostics),
		TrapReceivers: toMap(ctx, r, "trap_receivers", map[string]trapReceiverModel{}, &resp.Diagnostics),
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &empty)...)
}
