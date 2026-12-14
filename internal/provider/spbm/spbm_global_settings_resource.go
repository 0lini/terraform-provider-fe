// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package spbm

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	genResource "terraform-provider-fe/internal/provider/spbm/generated/resource_spbm_global_settings"
)

const spbmPath = "/v0/configuration/spbm"

var (
	_ resource.Resource                   = (*spbmGlobalsettingsResource)(nil)
	_ resource.ResourceWithConfigure      = (*spbmGlobalsettingsResource)(nil)
	_ resource.ResourceWithImportState    = (*spbmGlobalsettingsResource)(nil)
	_ resource.ResourceWithValidateConfig = (*spbmGlobalsettingsResource)(nil)
)

func NewSpbmGlobalsettingsResource() resource.Resource {
	return &spbmGlobalsettingsResource{}
}

type spbmGlobalsettingsResource struct {
	client *client.Client
}

type spbmGlobalsettingsResourceModel = genResource.SpbmGlobalSettingsModel

type spbmSettings struct {
	Enabled               *bool   `json:"enabled"`
	NicknameServerEnabled *bool   `json:"nicknameServerEnabled"`
	NicknameServerPrefix  *string `json:"nicknameServerPrefix"`
	SpbmConfigMode        *bool   `json:"spbmConfigMode"`
}

func (settings spbmSettings) model() spbmGlobalsettingsResourceModel {
	return spbmGlobalsettingsResourceModel{
		Enabled:               types.BoolPointerValue(settings.Enabled),
		NicknameServerEnabled: types.BoolPointerValue(settings.NicknameServerEnabled),
		NicknameServerPrefix:  types.StringPointerValue(settings.NicknameServerPrefix),
		SpbmConfigMode:        types.BoolPointerValue(settings.SpbmConfigMode),
	}
}

func (r *spbmGlobalsettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_spbm_global_settings"
}

func (r *spbmGlobalsettingsResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = genResource.SpbmGlobalSettingsResourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Manages global SPBM settings. Destroy removes the resource from Terraform state without changing the device. The nickname_server_prefix setting is only used when nickname_server_enabled is true. Changing spbm_config_mode requires saving the device configuration and rebooting separately.\n\nImport requires the literal ID `global` because this resource manages a single settings object per device. Use `terraform import fe_spbm_global_settings.example global` or an import block with `to = fe_spbm_global_settings.example` and `id = \"global\"`. Import reads the existing settings without modifying the device."
	for name, attribute := range resp.Schema.Attributes {
		if !attribute.IsOptional() || !attribute.IsComputed() {
			continue
		}
		switch attribute := attribute.(type) {
		case resourceschema.BoolAttribute:
			attribute.PlanModifiers = append(attribute.PlanModifiers, boolplanmodifier.UseStateForUnknown())
			resp.Schema.Attributes[name] = attribute
		case resourceschema.StringAttribute:
			attribute.PlanModifiers = append(attribute.PlanModifiers, stringplanmodifier.UseStateForUnknown())
			if name == "nickname_server_prefix" {
				attribute.MarkdownDescription += " Lowercase hexadecimal digits are accepted and normalized to uppercase when sent to the device. The value 0.00.00 is an alias for A.00.00. Terraform state retains the configured spelling when it is equivalent to the device value."
			}
			resp.Schema.Attributes[name] = attribute
		}
	}
}

func (r *spbmGlobalsettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (r *spbmGlobalsettingsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var prefix types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("nickname_server_prefix"), &prefix)...)
	if resp.Diagnostics.HasError() || prefix.IsNull() || prefix.IsUnknown() {
		return
	}
	if prefix.ValueString() == "0.0.0.0" {
		resp.Diagnostics.AddAttributeError(path.Root("nickname_server_prefix"), "Use the canonical nickname prefix",
			"Fabric Engine converts 0.0.0.0 to A.00.00. Configure A.00.00 directly so the configured value matches device state.")
		return
	}
	if !regexp.MustCompile(`^[0-9A-F]\.[0-9A-F]0\.00$`).MatchString(spbmNormalizePrefix(prefix.ValueString())) {
		resp.Diagnostics.AddAttributeError(path.Root("nickname_server_prefix"), "Invalid nickname server prefix", "nickname_server_prefix must use hexadecimal X.X0.00 format, from 0.00.00 to F.F0.00, for example A.00.00 or F.F0.00. Lowercase hexadecimal digits are accepted and normalized to uppercase.")
	}
}

func spbmNormalizePrefix(prefix string) string {
	prefix = strings.ToUpper(prefix)
	if prefix == "0.00.00" {
		return "A.00.00"
	}
	return prefix
}

func spbmPrefixesEqual(left, right types.String) bool {
	if left.IsNull() || left.IsUnknown() || right.IsNull() || right.IsUnknown() {
		return false
	}
	return spbmNormalizePrefix(left.ValueString()) == spbmNormalizePrefix(right.ValueString())
}

func spbmRequestBody(model spbmGlobalsettingsResourceModel) map[string]any {
	body := make(map[string]any)
	for name, value := range map[string]types.Bool{
		"enabled": model.Enabled, "nicknameServerEnabled": model.NicknameServerEnabled, "spbmConfigMode": model.SpbmConfigMode,
	} {
		if !value.IsNull() && !value.IsUnknown() {
			body[name] = value.ValueBool()
		}
	}
	if !model.NicknameServerPrefix.IsNull() && !model.NicknameServerPrefix.IsUnknown() {
		body["nicknameServerPrefix"] = spbmNormalizePrefix(model.NicknameServerPrefix.ValueString())
	}
	return body
}

func readSpbm(ctx context.Context, apiClient *client.Client) (spbmSettings, error) {
	var settings spbmSettings
	err := apiClient.Do(ctx, http.MethodGet, spbmPath, nil, &settings)
	return settings, err
}

func (r *spbmGlobalsettingsResource) write(ctx context.Context, model *spbmGlobalsettingsResourceModel, configuredMode types.Bool) error {
	prefix := model.NicknameServerPrefix
	current, err := readSpbm(ctx, r.client)
	if err != nil {
		return fmt.Errorf("read current SPBM settings: %w", err)
	}
	body := spbmRequestBody(*model)
	for name, value := range spbmRequestBody(current.model()) {
		if body[name] == value {
			delete(body, name)
		}
	}
	delete(body, "spbmConfigMode")
	writeMode := !configuredMode.IsNull() && !configuredMode.IsUnknown()
	if writeMode {
		if err := r.client.Do(ctx, http.MethodPatch, spbmPath, map[string]any{"spbmConfigMode": configuredMode.ValueBool()}, nil); err != nil {
			return fmt.Errorf("update SPBM configuration mode: %w", err)
		}
	}
	if len(body) != 0 {
		if err := r.client.Do(ctx, http.MethodPatch, spbmPath, body, nil); err != nil {
			return fmt.Errorf("update SPBM settings: %w", err)
		}
	}
	if writeMode || len(body) != 0 {
		current, err = readSpbm(ctx, r.client)
		if err != nil {
			return fmt.Errorf("refresh SPBM settings: %w", err)
		}
	}
	*model = current.model()
	if spbmPrefixesEqual(prefix, model.NicknameServerPrefix) {
		model.NicknameServerPrefix = prefix
	}
	return nil
}

func (r *spbmGlobalsettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data spbmGlobalsettingsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	var configuredMode types.Bool
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("spbm_config_mode"), &configuredMode)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &data, configuredMode); err != nil {
		resp.Diagnostics.AddError("Error creating fe_spbm_global_settings", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *spbmGlobalsettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data spbmGlobalsettingsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	settings, err := readSpbm(ctx, r.client)
	if client.NotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading fe_spbm_global_settings", err.Error())
		return
	}
	prefix := data.NicknameServerPrefix
	data = settings.model()
	if spbmPrefixesEqual(prefix, data.NicknameServerPrefix) {
		data.NicknameServerPrefix = prefix
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *spbmGlobalsettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data spbmGlobalsettingsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	var configuredMode types.Bool
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("spbm_config_mode"), &configuredMode)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &data, configuredMode); err != nil {
		resp.Diagnostics.AddError("Error updating fe_spbm_global_settings", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *spbmGlobalsettingsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data spbmGlobalsettingsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if !resp.Diagnostics.HasError() {
		resp.State.RemoveResource(ctx)
	}
}

func (r *spbmGlobalsettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID != "global" {
		resp.Diagnostics.AddError("Invalid SPBM import ID", "The import ID must be exactly \"global\" because fe_spbm_global_settings manages a single settings object per device. Example: terraform import fe_spbm_global_settings.example global")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &spbmGlobalsettingsResourceModel{})...)
}
