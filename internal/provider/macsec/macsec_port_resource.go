// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package macsec

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
)

var (
	_ resource.ResourceWithConfigure      = (*macsecPortResource)(nil)
	_ resource.ResourceWithImportState    = (*macsecPortResource)(nil)
	_ resource.ResourceWithValidateConfig = (*macsecPortResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*macsecPortResource)(nil)
)

type macsecPortResource struct{ client *client.Client }

// NewMacsecPortResource constructs the fe_macsec_port resource.
func NewMacsecPortResource() resource.Resource { return &macsecPortResource{} }

// macsecPortModel is handwritten, like the schema: the body of the port
// endpoint is an anyOf with the discriminator macsecType, which
// tfplugingen-openapi cannot express (see "MACsec" in gen/README.md).
type macsecPortModel struct {
	Port                    types.String `tfsdk:"port"`
	MacsecType              types.String `tfsdk:"macsec_type"`
	ConnectivityAssociation types.String `tfsdk:"connectivity_association"`
	CipherSuite             types.String `tfsdk:"cipher_suite"`
	// STATIC (StaticMacsecSettingsPerPort)
	Enabled           types.Bool   `tfsdk:"enabled"`
	EncryptionEnabled types.Bool   `tfsdk:"encryption_enabled"`
	OffsetValue       types.String `tfsdk:"offset_value"`
	// MKA (MacsecMKASettingsPerPort)
	MkaProfile    types.String `tfsdk:"mka_profile"`
	MkaEnabled    types.Bool   `tfsdk:"mka_enabled"`
	ActorPriority types.Int64  `tfsdk:"actor_priority"`
}

// portSettings is the request and response body of the port endpoint, with
// the fields of both shapes. Requests only carry those of their type.
type portSettings struct {
	MacsecType              *string `json:"macsecType,omitempty"`
	ConnectivityAssociation *string `json:"connectivityAssociation,omitempty"`
	CipherSuite             *string `json:"cipherSuite,omitempty"`
	Enabled                 *bool   `json:"enabled,omitempty"`
	EncryptionEnabled       *bool   `json:"encryptionEnabled,omitempty"`
	OffsetValue             *string `json:"offsetValue,omitempty"`
	MkaProfile              *string `json:"mkaProfile,omitempty"`
	MkaEnabled              *bool   `json:"mkaEnabled,omitempty"`
	ActorPriority           *int64  `json:"actorPriority,omitempty"`
}

// portTypeSettings names the attributes that belong to one type only.
// cipher_suite and connectivity_association belong to both.
var portTypeSettings = map[string][]string{
	typeStatic: {"enabled", "encryption_enabled", "offset_value"},
	typeMKA:    {"mka_profile", "mka_enabled", "actor_priority"},
}

// portDescriptions is shared with the fe_macsec data source.
var portDescriptions = map[string]string{
	"macsec_type":              "How the port gets its keys: `STATIC` uses the key of the connectivity association directly, `MKA` negotiates keys with MACsec Key Agreement.",
	"connectivity_association": "The name of the connectivity association (`fe_macsec_connectivity_association`) the port uses.",
	"cipher_suite":             "The cipher suite: `GCM_AES_128` or `GCM_AES_256`.",
	"enabled":                  "`STATIC` only. Whether MACsec is enabled on the port.",
	"encryption_enabled":       "`STATIC` only. Whether the frames are encrypted, not only authenticated.",
	"offset_value":             "`STATIC` only. The confidentiality offset, the part of each frame that stays unencrypted: `NONE`, `IPv4_OFFSET` or `IPv6_OFFSET`.",
	"mka_profile":              "`MKA` only. The MKA profile (`fe_macsec_mka_profile`) the port uses.",
	"mka_enabled":              "`MKA` only. Whether MKA is enabled on the port.",
	"actor_priority":           "`MKA` only. The key server priority of the port, 0 to 255; the lower number wins.",
}

func (r *macsecPortResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_macsec_port"
}

func (r *macsecPortResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	const kept = " Left out, the switch decides when the resource is created and the value is kept afterwards."
	// A setting the device does not report is null in the state, and the
	// device may report it after the next change: such a value is planned as
	// unknown, not as null (UseNonNullStateForUnknown).
	useStateBool := []planmodifier.Bool{boolplanmodifier.UseNonNullStateForUnknown()}
	useStateString := []planmodifier.String{stringplanmodifier.UseNonNullStateForUnknown()}
	offsets := []validator.String{stringvalidator.OneOf("NONE", "IPv4_OFFSET", "IPv6_OFFSET")}
	resp.Schema = resourceschema.Schema{
		MarkdownDescription: "Manages the MACsec settings of one port. `macsec_type` selects one of two sets of settings: " +
			"`STATIC` (`enabled`, `encryption_enabled`, `offset_value`) or `MKA` (`mka_profile`, `mka_enabled`, " +
			"`actor_priority`); settings of the other type cannot be set. `connectivity_association` and `cipher_suite` " +
			"belong to both.\n\n" +
			"Set `connectivity_association` and `mka_profile` from the `name` of the `fe_macsec_connectivity_association` " +
			"and `fe_macsec_mka_profile` resources, so that Terraform creates those first and releases the port before it " +
			"deletes them. Whether the switch expects the name or the ID of the profile in `mka_profile` was not verified.\n\n" +
			"According to the API definition a change replaces all MACsec settings of the port (not verified), so the " +
			"provider sends every setting it knows. Changing `macsec_type` or `port` replaces the resource: the old " +
			"settings are removed first.\n\n" +
			"**Destroy disables MACsec on the port**: the switch has no delete request for it, so the provider sends the " +
			"current `macsec_type` with `enabled = false` (or `mka_enabled = false`) and without connectivity association. " +
			"That this releases the connectivity association and the profile was not verified: the provider reads the " +
			"port afterwards, and the destroy fails if the switch still reports one of them.\n\n" +
			licenseNote + " " + untestedNote,
		Attributes: map[string]resourceschema.Attribute{
			"port": resourceschema.StringAttribute{
				Required: true,
				MarkdownDescription: "The name of the port, for example `1:5`. Changing it replaces the resource: MACsec is " +
					"disabled on the old port and the new one configured.",
				Validators:    []validator.String{stringvalidator.RegexMatches(portName, "must be a port name, for example 1:5")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			// Replacing is the conservative choice: it is not known whether
			// the device changes the type of a configured port in one
			// request. A replacement disables the old type first.
			"macsec_type": resourceschema.StringAttribute{
				Required:            true,
				MarkdownDescription: portDescriptions["macsec_type"] + " Changing it replaces the resource.",
				Validators:          []validator.String{stringvalidator.OneOf(typeStatic, typeMKA)},
				// An imported port without MACsec settings has no type in the
				// state: setting one changes nothing that had to be removed.
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplaceIf(
					func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
						resp.RequiresReplace = !req.StateValue.IsNull()
					},
					"Changing the MACsec type of a port that has one replaces the resource.",
					"Changing the MACsec type of a port that has one replaces the resource.",
				)},
			},
			// Not computed: a port without this attribute has no association.
			"connectivity_association": resourceschema.StringAttribute{
				Optional:            true,
				MarkdownDescription: portDescriptions["connectivity_association"] + " Left out, the port has none.",
				Validators:          []validator.String{stringvalidator.LengthBetween(5, 32)},
			},
			"cipher_suite": resourceschema.StringAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: portDescriptions["cipher_suite"] + kept,
				Validators:          []validator.String{stringvalidator.OneOf("GCM_AES_128", "GCM_AES_256")},
				PlanModifiers:       useStateString,
			},
			"enabled": resourceschema.BoolAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: portDescriptions["enabled"] + kept,
				PlanModifiers:       useStateBool,
			},
			"encryption_enabled": resourceschema.BoolAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: portDescriptions["encryption_enabled"] + kept,
				PlanModifiers:       useStateBool,
			},
			"offset_value": resourceschema.StringAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: portDescriptions["offset_value"] + kept,
				Validators:          offsets,
				PlanModifiers:       useStateString,
			},
			// Not computed, like connectivity_association.
			"mka_profile": resourceschema.StringAttribute{
				Optional:            true,
				MarkdownDescription: portDescriptions["mka_profile"] + " Left out, the port has none.",
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 16)}, // the length of a profile name
			},
			"mka_enabled": resourceschema.BoolAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: portDescriptions["mka_enabled"] + kept,
				PlanModifiers:       useStateBool,
			},
			"actor_priority": resourceschema.Int64Attribute{
				Optional: true, Computed: true,
				MarkdownDescription: portDescriptions["actor_priority"] + kept + " The OpenAPI default is `16`.",
				Validators:          []validator.Int64{int64validator.Between(0, 255)},
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseNonNullStateForUnknown()},
			},
		},
	}
}

func (r *macsecPortResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

// ValidateConfig rejects settings of the type that macsec_type does not
// select. The device would have to refuse them, or ignore them without a
// word; which of the two it does is not known.
func (r *macsecPortResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var macsecType types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("macsec_type"), &macsecType)...)
	if resp.Diagnostics.HasError() || macsecType.IsNull() || macsecType.IsUnknown() {
		return
	}
	for otherType, names := range portTypeSettings {
		if otherType == macsecType.ValueString() {
			continue
		}
		for _, name := range names {
			var value attr.Value
			resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(name), &value)...)
			if value != nil && !value.IsNull() {
				resp.Diagnostics.AddAttributeError(path.Root(name), "Setting of the other MACsec type",
					name+" is a setting of macsec_type = \""+otherType+"\" and cannot be set with macsec_type = \""+macsecType.ValueString()+"\".")
			}
		}
	}
}

// ModifyPlan plans the computed settings of the other type as null instead of
// unknown: they are never stored (see apply).
func (r *macsecPortResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var macsecType types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("macsec_type"), &macsecType)...)
	if resp.Diagnostics.HasError() {
		return
	}
	switch macsecType.ValueString() { // empty while unknown
	case typeStatic:
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("mka_enabled"), types.BoolNull())...)
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("actor_priority"), types.Int64Null())...)
	case typeMKA:
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("enabled"), types.BoolNull())...)
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("encryption_enabled"), types.BoolNull())...)
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("offset_value"), types.StringNull())...)
	}
}

// plannedPort returns the PUT body for model: macsecType and every known
// setting of that type. PUT replaces the settings of the port, so settings
// kept from the state are sent too; null and unknown ones are left out.
func plannedPort(model macsecPortModel) portSettings {
	settings := portSettings{
		MacsecType:              model.MacsecType.ValueStringPointer(),
		ConnectivityAssociation: knownString(model.ConnectivityAssociation),
		CipherSuite:             knownString(model.CipherSuite),
	}
	if model.MacsecType.ValueString() == typeMKA {
		settings.MkaProfile = knownString(model.MkaProfile)
		settings.MkaEnabled = knownBool(model.MkaEnabled)
		settings.ActorPriority = knownInt64(model.ActorPriority)
	} else {
		settings.Enabled = knownBool(model.Enabled)
		settings.EncryptionEnabled = knownBool(model.EncryptionEnabled)
		settings.OffsetValue = knownString(model.OffsetValue)
	}
	return settings
}

// disabledPort is what destroy sends: the API has no DELETE for a port. The
// device answers 204 to both bodies (measured); that they also release the
// association and the profile of a configured port is not verified.
func disabledPort(macsecType string) portSettings {
	off := false
	if macsecType == typeMKA {
		return portSettings{MacsecType: &macsecType, MkaEnabled: &off}
	}
	return portSettings{MacsecType: &macsecType, Enabled: &off}
}

// reference converts the name of an association or a profile; the device
// may report "none" as an empty string.
func reference(value *string) types.String {
	if value == nil || *value == "" {
		return types.StringNull()
	}
	return types.StringValue(*value)
}

// apply stores what the device reports in model.
//
// A port without MACsec settings reads as {} (measured), while the CLI of
// the same switch shows its MACsec status as disabled. A missing enabled or
// mkaEnabled of the port's type is therefore stored as false; every other
// missing setting is null. A missing macsecType keeps the configured one:
// the measured device does not return the type it accepted in a PUT without
// connectivity association.
//
// Settings of the other type are not stored, whatever the device returns
// for them (not known): they cannot be configured and mean nothing here.
func (current portSettings) apply(model *macsecPortModel) {
	if current.MacsecType != nil {
		model.MacsecType = types.StringValue(*current.MacsecType)
	}
	model.ConnectivityAssociation = reference(current.ConnectivityAssociation)
	model.CipherSuite = types.StringPointerValue(current.CipherSuite)
	model.Enabled = types.BoolPointerValue(current.Enabled)
	model.EncryptionEnabled = types.BoolPointerValue(current.EncryptionEnabled)
	model.OffsetValue = types.StringPointerValue(current.OffsetValue)
	model.MkaProfile = reference(current.MkaProfile)
	model.MkaEnabled = types.BoolPointerValue(current.MkaEnabled)
	model.ActorPriority = types.Int64PointerValue(current.ActorPriority)
	switch model.MacsecType.ValueString() {
	case typeStatic:
		if current.Enabled == nil {
			model.Enabled = types.BoolValue(false)
		}
		model.MkaProfile, model.MkaEnabled, model.ActorPriority = types.StringNull(), types.BoolNull(), types.Int64Null()
	case typeMKA:
		if current.MkaEnabled == nil {
			model.MkaEnabled = types.BoolValue(false)
		}
		model.Enabled, model.EncryptionEnabled, model.OffsetValue = types.BoolNull(), types.BoolNull(), types.StringNull()
	}
}

func (r *macsecPortResource) read(ctx context.Context, model *macsecPortModel) error {
	var current portSettings
	if err := r.client.Do(ctx, http.MethodGet, portPath(model.Port), nil, &current); err != nil {
		return err
	}
	current.apply(model)
	return nil
}

// write replaces the settings of the port and refreshes model from the device.
//
// The state gets what the device reports, not what was planned. A device
// that leaves a setting out of the GET although the PUT set it would make
// Terraform fail the apply with "Provider produced inconsistent result".
// That is intended: it is loud, and the alternative is a state that claims a
// value nobody read.
func (r *macsecPortResource) write(ctx context.Context, model *macsecPortModel) error {
	if err := r.client.Do(ctx, http.MethodPut, portPath(model.Port), plannedPort(*model), nil); err != nil {
		return err
	}
	return r.read(ctx, model)
}

func (r *macsecPortResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data macsecPortModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if err := r.write(ctx, &data); err != nil {
		resp.Diagnostics.AddError("Error creating fe_macsec_port", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *macsecPortResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data macsecPortModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if err := r.read(ctx, &data); err != nil {
		if client.NotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading fe_macsec_port", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *macsecPortResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data macsecPortModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if err := r.write(ctx, &data); err != nil {
		resp.Diagnostics.AddError("Error updating fe_macsec_port", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *macsecPortResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data macsecPortModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	// An imported port without MACsec settings has no type: nothing to disable.
	if data.MacsecType.IsNull() {
		return
	}
	if err := r.disable(ctx, data); err != nil && !client.NotFound(err) {
		// The resource stays in the state: the port may still hold settings.
		resp.Diagnostics.AddError("Error resetting fe_macsec_port", err.Error())
	}
}

// disable sends the request that stands in for a delete and checks its
// effect. The device answers 204 to it (measured), but only a port without
// settings was measured: whether it releases the connectivity association and
// the profile of a configured port is not known. A port that still reports
// one is not reset, and Terraform would go on to delete an association or a
// profile that is in use, so that is an error.
func (r *macsecPortResource) disable(ctx context.Context, data macsecPortModel) error {
	if err := r.client.Do(ctx, http.MethodPut, portPath(data.Port), disabledPort(data.MacsecType.ValueString()), nil); err != nil {
		return err
	}
	var current portSettings
	if err := r.client.Do(ctx, http.MethodGet, portPath(data.Port), nil, &current); err != nil {
		if client.NotFound(err) {
			return err
		}
		return fmt.Errorf("read the port after disabling MACsec on it: %w", err)
	}
	var kept []string
	if association := reference(current.ConnectivityAssociation); !association.IsNull() {
		kept = append(kept, "connectivity association "+association.ValueString())
	}
	if profile := reference(current.MkaProfile); !profile.IsNull() {
		kept = append(kept, "MKA profile "+profile.ValueString())
	}
	if len(kept) != 0 {
		return fmt.Errorf("the switch accepted the request that disables MACsec on port %s but the port still uses %s; "+
			"remove the MACsec settings of the port on the switch, then run the destroy again",
			data.Port.ValueString(), strings.Join(kept, " and "))
	}
	return nil
}

func (r *macsecPortResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !portName.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid MACsec port import ID",
			"The import ID must be a port name. Example: terraform import fe_macsec_port.uplink 1:5")
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("port"), req, resp)
}
