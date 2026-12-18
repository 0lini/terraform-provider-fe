// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package macsec

import (
	"context"
	"net/http"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	gen "terraform-provider-fe/internal/provider/macsec/generated/resource_macsec_mka_profile"
)

var (
	_ resource.ResourceWithConfigure   = (*macsecMkaProfileResource)(nil)
	_ resource.ResourceWithImportState = (*macsecMkaProfileResource)(nil)
)

type macsecMkaProfileResource struct{ client *client.Client }

// NewMacsecMkaProfileResource constructs the fe_macsec_mka_profile resource.
func NewMacsecMkaProfileResource() resource.Resource { return &macsecMkaProfileResource{} }

// profileSettings is the body of the create (with id and name) and of the
// update request (without). cipherSuite is not in it: the device refuses it
// in both requests (measured: 400 "Property is read-only - 'cipherSuite'").
type profileSettings struct {
	ID                   *int64  `json:"id,omitempty"`
	Name                 *string `json:"name,omitempty"`
	IncludeSCIEnabled    *bool   `json:"includeSCIEnabled,omitempty"`
	OffsetValue          *string `json:"offsetValue,omitempty"`
	ReplayProtectEnabled *bool   `json:"replayProtectEnabled,omitempty"`
	ReplayProtectWindow  *int64  `json:"replayProtectWindow,omitempty"`
}

// profileResponse is what the device returns for a profile.
type profileResponse struct {
	profileSettings
	CipherSuite *string  `json:"cipherSuite"`
	Ports       []string `json:"ports"`
}

var profileDescriptions = map[string]string{
	"include_sci_enabled":    "Whether the Secure Channel Identifier (SCI) is included in the MACsec tag. Left out, the switch's value is kept; the OpenAPI default is `true`.",
	"offset_value":           "The confidentiality offset, the part of each frame that stays unencrypted: `NONE`, `IPv4_OFFSET` or `IPv6_OFFSET`. Left out, the switch's value is kept; the OpenAPI default is `NONE`.",
	"replay_protect_enabled": "Whether replay protection is enabled. Left out, the switch's value is kept; the OpenAPI default is `false`.",
	"replay_protect_window":  "The replay protection window: 0, or 5 to 500. Left out, the switch's value is kept; the OpenAPI default is `0`.",
}

func (r *macsecMkaProfileResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_macsec_mka_profile"
}

func (r *macsecMkaProfileResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = gen.MacsecMkaProfileResourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Manages a MACsec Key Agreement (MKA) profile, which ports with `macsec_type = \"MKA\"` " +
		"(`fe_macsec_port`) use.\n\n" +
		"Settings left out of the configuration keep their value on the switch. The API definition has no request that " +
		"changes `id` or `name`: changing one of them replaces the profile.\n\n" +
		"It is assumed that the switch does not delete a profile while a port uses it. Set `mka_profile` of " +
		"`fe_macsec_port` from this resource's `name`, so that Terraform releases the ports first.\n\n" +
		licenseNote + " " + untestedNote

	for name, attribute := range resp.Schema.Attributes {
		switch typed := attribute.(type) {
		case resourceschema.BoolAttribute:
			typed.MarkdownDescription = profileDescriptions[name]
			typed.PlanModifiers = append(typed.PlanModifiers, boolplanmodifier.UseNonNullStateForUnknown())
			resp.Schema.Attributes[name] = typed
		case resourceschema.Int64Attribute:
			if name == "id" {
				typed.MarkdownDescription = "The ID of the profile, 1 to 512. Changing it replaces the profile."
				typed.PlanModifiers = append(typed.PlanModifiers, int64planmodifier.RequiresReplace())
			} else { // replay_protect_window: an anyOf in the OpenAPI, which the generator cannot express
				typed.MarkdownDescription = profileDescriptions[name]
				typed.Validators = []validator.Int64{int64validator.Any(int64validator.OneOf(0), int64validator.Between(5, 500))}
				typed.PlanModifiers = append(typed.PlanModifiers, int64planmodifier.UseNonNullStateForUnknown())
			}
			resp.Schema.Attributes[name] = typed
		case resourceschema.StringAttribute:
			switch name {
			case "name":
				// The update request of the OpenAPI has no name.
				typed.MarkdownDescription = "The name of the profile, 1 to 16 characters. Changing it replaces the profile."
				typed.PlanModifiers = append(typed.PlanModifiers, stringplanmodifier.RequiresReplace())
			case "cipher_suite":
				// Generated as optional; read-only on the device (measured).
				typed.Optional, typed.Validators = false, nil
				typed.MarkdownDescription = "The cipher suite the switch reports for the profile: `GCM_AES_128` or " +
					"`GCM_AES_256`. Read-only in a profile; the cipher suite is set per port (`fe_macsec_port`)."
				typed.PlanModifiers = append(typed.PlanModifiers, stringplanmodifier.UseNonNullStateForUnknown())
			default:
				typed.MarkdownDescription = profileDescriptions[name]
				typed.PlanModifiers = append(typed.PlanModifiers, stringplanmodifier.UseNonNullStateForUnknown())
			}
			resp.Schema.Attributes[name] = typed
		case resourceschema.ListAttribute: // ports
			typed.MarkdownDescription = "The ports that use the profile, as the switch reports them."
			resp.Schema.Attributes[name] = typed
		}
	}
}

func (r *macsecMkaProfileResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

// read refreshes model from the device. The ID is the identity; the name is
// taken from the device when it returns one. A device that returns the name
// in another spelling than it was created with (not verified) would make
// every plan replace the profile.
func (r *macsecMkaProfileResource) read(ctx context.Context, model *gen.MacsecMkaProfileModel) (profileSettings, error) {
	var current profileResponse
	if err := r.client.Do(ctx, http.MethodGet, profilePath(model.Id), nil, &current); err != nil {
		return current.profileSettings, err
	}
	if current.Name != nil {
		model.Name = types.StringValue(*current.Name)
	}
	model.CipherSuite = types.StringPointerValue(current.CipherSuite)
	model.IncludeSciEnabled = types.BoolPointerValue(current.IncludeSCIEnabled)
	model.OffsetValue = types.StringPointerValue(current.OffsetValue)
	model.ReplayProtectEnabled = types.BoolPointerValue(current.ReplayProtectEnabled)
	model.ReplayProtectWindow = types.Int64PointerValue(current.ReplayProtectWindow)
	model.Ports = portList(current.Ports)
	return current.profileSettings, nil
}

// plannedProfile leaves out null and unknown settings, id and name.
func plannedProfile(model gen.MacsecMkaProfileModel) profileSettings {
	return profileSettings{
		IncludeSCIEnabled: knownBool(model.IncludeSciEnabled), OffsetValue: knownString(model.OffsetValue),
		ReplayProtectEnabled: knownBool(model.ReplayProtectEnabled), ReplayProtectWindow: knownInt64(model.ReplayProtectWindow),
	}
}

// changed returns want when it is known and differs from the current value.
func changed[T comparable](want, current *T) *T {
	if want == nil || (current != nil && *want == *current) {
		return nil
	}
	return want
}

// profileUpdate returns the update request that changes current to want with
// only the changed settings, and whether there is anything to send.
func profileUpdate(current, want profileSettings) (profileSettings, bool) {
	update := profileSettings{
		IncludeSCIEnabled:    changed(want.IncludeSCIEnabled, current.IncludeSCIEnabled),
		OffsetValue:          changed(want.OffsetValue, current.OffsetValue),
		ReplayProtectEnabled: changed(want.ReplayProtectEnabled, current.ReplayProtectEnabled),
		ReplayProtectWindow:  changed(want.ReplayProtectWindow, current.ReplayProtectWindow),
	}
	return update, update != (profileSettings{})
}

func (r *macsecMkaProfileResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data gen.MacsecMkaProfileModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	body := plannedProfile(data)
	body.ID, body.Name = data.Id.ValueInt64Pointer(), data.Name.ValueStringPointer()
	if err := r.client.Do(ctx, http.MethodPost, profilesPath, body, nil); err != nil {
		resp.Diagnostics.AddError("Error creating fe_macsec_mka_profile", err.Error())
		return
	}
	if _, err := r.read(ctx, &data); err != nil {
		// The profile exists: without a state Terraform would create it again.
		// Unlike a connectivity association it cannot be stored complete
		// without the read, which fills the computed settings, so this is an
		// error and the profile is stored as tainted: the next apply replaces it.
		resp.Diagnostics.AddError("Error reading fe_macsec_mka_profile after creating it", err.Error())
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), data.Id)...)
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), data.Name)...)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *macsecMkaProfileResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data gen.MacsecMkaProfileModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if _, err := r.read(ctx, &data); err != nil {
		if client.NotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading fe_macsec_mka_profile", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *macsecMkaProfileResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data gen.MacsecMkaProfileModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	want := plannedProfile(data)
	current, err := r.read(ctx, &data)
	if err == nil {
		if update, needed := profileUpdate(current, want); needed {
			if err = r.client.Do(ctx, http.MethodPatch, profilePath(data.Id), update, nil); err == nil {
				_, err = r.read(ctx, &data)
			}
		}
	}
	if err != nil {
		resp.Diagnostics.AddError("Error updating fe_macsec_mka_profile", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *macsecMkaProfileResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data gen.MacsecMkaProfileModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if err := r.client.Do(ctx, http.MethodDelete, profilePath(data.Id), nil, nil); err != nil && !client.NotFound(err) {
		resp.Diagnostics.AddError("Error deleting fe_macsec_mka_profile", err.Error())
	}
}

func (r *macsecMkaProfileResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil || id < 1 || id > 512 {
		resp.Diagnostics.AddError("Invalid MACsec MKA profile import ID",
			"The import ID must be a profile ID from 1 to 512. Example: terraform import fe_macsec_mka_profile.uplink 1")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}
