// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package macsec

import (
	"context"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	gen "terraform-provider-fe/internal/provider/macsec/generated/resource_macsec_global_settings"
)

var (
	_ resource.ResourceWithConfigure   = (*macsecGlobalSettingsResource)(nil)
	_ resource.ResourceWithImportState = (*macsecGlobalSettingsResource)(nil)
)

type macsecGlobalSettingsResource struct{ client *client.Client }

// NewMacsecGlobalSettingsResource constructs the fe_macsec_global_settings resource.
func NewMacsecGlobalSettingsResource() resource.Resource { return &macsecGlobalSettingsResource{} }

func (r *macsecGlobalSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_macsec_global_settings"
}

func (r *macsecGlobalSettingsResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = gen.MacsecGlobalSettingsResourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Enables or disables MACsec on the switch. Declare at most one of these resources per switch.\n\n" +
		"After every change the provider reads the setting back and fails when the switch reports another value than the " +
		"configured one. A virtual Fabric Engine 9.4.0.0 without MACsec license accepted `enabled = false` and kept " +
		"reporting `true`, and refused `enabled = true` with `MACsec flag cannot be enabled when PTP is enabled.`; the reason " +
		"is not known.\n\n" +
		"**Destroy leaves the setting on the switch as it is** and only removes the resource from the state: the OpenAPI " +
		"definition has no default for it, so there is no value to reset it to.\n\n" +
		licenseNote + " " + untestedNote
	resp.Schema.Attributes["enabled"] = resourceschema.BoolAttribute{
		Required:            true,
		MarkdownDescription: "Whether MACsec is enabled on the switch.",
	}
}

func (r *macsecGlobalSettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

// write sets the planned value and compares it with what the device reports
// afterwards. The device that was measured (virtual Fabric Engine 9.4.0.0
// without MACsec license) answered 204 to {"enabled":false} and still
// reported true. Storing the reported value would be a change Terraform
// rejects as an inconsistent result, and storing the planned one would hide
// the difference until the next plan, so this is an error.
func (r *macsecGlobalSettingsResource) write(ctx context.Context, planned types.Bool) error {
	body := struct {
		Enabled bool `json:"enabled"`
	}{planned.ValueBool()}
	if err := r.client.Do(ctx, http.MethodPatch, globalPath, body, nil); err != nil {
		return err
	}
	reported, err := readGlobal(ctx, r.client)
	if err != nil {
		return fmt.Errorf("read the MACsec setting back: %w", err)
	}
	if !reported.Equal(planned) {
		return fmt.Errorf("the switch accepted enabled = %t but still reports enabled = %s; the setting was not changed", planned.ValueBool(), reported)
	}
	return nil
}

func (r *macsecGlobalSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data gen.MacsecGlobalSettingsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if err := r.write(ctx, data.Enabled); err != nil {
		resp.Diagnostics.AddError("Error creating fe_macsec_global_settings", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *macsecGlobalSettingsResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	enabled, err := readGlobal(ctx, r.client)
	if err != nil {
		resp.Diagnostics.AddError("Error reading fe_macsec_global_settings", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &gen.MacsecGlobalSettingsModel{Enabled: enabled})...)
}

func (r *macsecGlobalSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data gen.MacsecGlobalSettingsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if err := r.write(ctx, data.Enabled); err != nil {
		resp.Diagnostics.AddError("Error updating fe_macsec_global_settings", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// Delete sends nothing. Other singletons of this provider reset the setting
// to its OpenAPI default; MACsec has none, the one measured factory value is
// true, and that device did not apply a change to false.
func (r *macsecGlobalSettingsResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *macsecGlobalSettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID != "global" {
		resp.Diagnostics.AddError("Invalid MACsec import ID", "The import ID must be exactly \"global\" because "+
			"fe_macsec_global_settings manages a single settings object per switch. "+
			"Example: terraform import fe_macsec_global_settings.this global")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &gen.MacsecGlobalSettingsModel{})...)
}
