// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package snmp

import (
	"context"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
)

var (
	_ resource.ResourceWithConfigure   = (*snmpSettingsResource)(nil)
	_ resource.ResourceWithImportState = (*snmpSettingsResource)(nil)
)

type snmpSettingsResource struct{ client *client.Client }

// NewSnmpSettingsResource constructs the fe_snmp_settings resource.
func NewSnmpSettingsResource() resource.Resource { return &snmpSettingsResource{} }

type snmpSettingsModel struct {
	Name     types.String `tfsdk:"name"`
	Contact  types.String `tfsdk:"contact"`
	Location types.String `tfsdk:"location"`
	Enabled  types.Bool   `tfsdk:"enabled"`
	EngineID types.String `tfsdk:"engine_id"`
}

func (r *snmpSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_snmp_settings"
}

func (r *snmpSettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	text := func(description string, validators ...validator.String) schema.StringAttribute {
		return schema.StringAttribute{
			Optional: true, Computed: true, MarkdownDescription: description,
			Validators:    append(validators, stringvalidator.LengthAtMost(255)),
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages the system information of the SNMP agent and whether it is enabled. Settings left out of the " +
			"configuration keep their value on the switch. Destroy only removes the resource from the Terraform state: the settings, " +
			"also `enabled`, stay as they are. Declare at most one of these resources per switch.",
		Attributes: map[string]schema.Attribute{
			"name":     text("System name (`sysName`). This is also the host name of the switch, shown in the CLI prompt. It must not contain white space.", name(255)...),
			"contact":  text("Contact for the switch (`sysContact`)."),
			"location": text("Location of the switch (`sysLocation`)."),
			"enabled": schema.BoolAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "Whether the SNMP agent is enabled, for all versions. The switch has one setting for SNMPv1, SNMPv2c and SNMPv3.",
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"engine_id": schema.StringAttribute{
				Computed: true, MarkdownDescription: "SNMPv3 engine ID of the switch.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *snmpSettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (r *snmpSettingsResource) read(ctx context.Context) (snmpSettingsModel, error) {
	settings, err := readSNMP(ctx, r.client)
	if err != nil {
		return snmpSettingsModel{}, err
	}
	return snmpSettingsModel{
		Name: types.StringPointerValue(settings.Name), Contact: types.StringPointerValue(settings.Contact),
		Location: types.StringPointerValue(settings.Location), Enabled: types.BoolValue(settings.V1V2.Enable),
		EngineID: types.StringValue(settings.EngineID),
	}, nil
}

func (r *snmpSettingsResource) write(ctx context.Context, plan snmpSettingsModel) (snmpSettingsModel, error) {
	known := func(value types.String) *string {
		if value.IsUnknown() {
			return nil
		}
		return value.ValueStringPointer()
	}
	body := struct {
		Name     *string `json:"name,omitempty"`
		Contact  *string `json:"contact,omitempty"`
		Location *string `json:"location,omitempty"`
	}{known(plan.Name), known(plan.Contact), known(plan.Location)}
	if body.Name != nil || body.Contact != nil || body.Location != nil {
		if err := r.client.Do(ctx, http.MethodPatch, snmpPath, body, nil); err != nil {
			return plan, err
		}
	}
	if !plan.Enabled.IsUnknown() && !plan.Enabled.IsNull() {
		if err := r.setEnabled(ctx, plan.Enabled.ValueBool()); err != nil {
			return plan, err
		}
	}
	return r.read(ctx)
}

// setEnabled sets the switch for all SNMP versions on or off. PATCH cannot do
// that, so it sends the SNMPv1/v2c settings again as they are, with the new
// value. Communities are readable in clear text. The switch applies the value
// to SNMPv3 as well and keeps the users.
func (r *snmpSettingsResource) setEnabled(ctx context.Context, enabled bool) error {
	defer lock(r.client)()
	settings, err := readSNMP(ctx, r.client)
	if err != nil || settings.V1V2.Enable == enabled {
		return err
	}
	return r.client.Do(ctx, http.MethodPut, snmpPath+"/v1v2", withEnable(settings.V1V2, enabled), nil)
}

func (r *snmpSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan snmpSettingsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	model, err := r.write(ctx, plan)
	if err != nil {
		resp.Diagnostics.AddError("Error creating fe_snmp_settings", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *snmpSettingsResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	model, err := r.read(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Error reading fe_snmp_settings", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *snmpSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan snmpSettingsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	model, err := r.write(ctx, plan)
	if err != nil {
		resp.Diagnostics.AddError("Error updating fe_snmp_settings", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

// Delete leaves the settings on the switch, also whether SNMP is enabled.
func (r *snmpSettingsResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *snmpSettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if importGlobal(req, resp, "fe_snmp_settings") {
		resp.Diagnostics.Append(resp.State.Set(ctx, &snmpSettingsModel{})...)
	}
}
