// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package spbm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	"terraform-provider-fe/internal/provider/isis"
	genInstanceResource "terraform-provider-fe/internal/provider/spbm/generated/resource_spbm_instance"
)

var (
	_ resource.ResourceWithConfigure      = (*spbmInstanceResource)(nil)
	_ resource.ResourceWithImportState    = (*spbmInstanceResource)(nil)
	_ resource.ResourceWithValidateConfig = (*spbmInstanceResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*spbmInstanceResource)(nil)
)

func NewSpbmInstanceResource() resource.Resource {
	return &spbmInstanceResource{}
}

type spbmInstanceResource struct{ client *client.Client }
type spbmInstanceResourceModel struct {
	AreaType                 types.String `tfsdk:"area_type"`
	Id                       types.Int64  `tfsdk:"id"`
	IpShortcutEnabled        types.Bool   `tfsdk:"ip_shortcut_enabled"`
	Ipv6shortcutEnabled      types.Bool   `tfsdk:"ipv6shortcut_enabled"`
	LsdbTrapEnabled          types.Bool   `tfsdk:"lsdb_trap_enabled"`
	MulticastEnabled         types.Bool   `tfsdk:"multicast_enabled"`
	MulticastFwdCacheTimeout types.Int64  `tfsdk:"multicast_fwd_cache_timeout"`
	NodeNickname             types.String `tfsdk:"node_nickname"`
	Origin                   types.String `tfsdk:"origin"`
	PrimaryVlan              types.Int64  `tfsdk:"primary_vlan"`
	StpMultihoming           types.Bool   `tfsdk:"stp_multihoming"`
	Vlans                    types.Set    `tfsdk:"vlans"`
}

func (r *spbmInstanceResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_spbm_instance"
}

func (r *spbmInstanceResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = genInstanceResource.SpbmInstanceResourceSchema(ctx)
	delete(resp.Schema.Attributes, "spbm_id")
	resp.Schema.MarkdownDescription = "Manages SPBM instance settings for one area. HOME creates an instance with one or two backbone VLAN (B-VLAN) IDs. These B-VLANs do not need to exist on the device when the instance is created, but must exist before IS-IS is enabled; otherwise the device reports 'SPBM Vlan must exist'. Destroy deletes the HOME instance. REMOTE configures an existing HOME instance with the same id through PATCH, and destroy only removes Terraform state because the API supports instance deletion only for HOME. Reference the HOME resource's id to establish ordering. Existing instances are adopted only when configured VLAN bindings match. Changing id or area_type requires replacement. VLAN membership and primary_vlan update in place through the VLAN-specific PUT endpoint before other settings are updated through PATCH. Successful intermediate changes are saved in state if a later operation fails. Omitted settings are preserved and origin is read-only. Declare at most one resource per instance and area. Import using `HOME/7` or `REMOTE/7`, for example `terraform import fe_spbm_instance.home HOME/7`. A setting that the switch only accepts while IS-IS is disabled, such as node_nickname, is applied by disabling IS-IS in every area and enabling it again: the switch leaves the fabric for a moment, so do not change it on a switch that is only managed through the fabric."

	resp.Schema.MarkdownDescription += " Creating, adopting, updating, or deleting an instance requires SPBM configuration mode (spbmConfigMode) to be enabled on the device; it is checked before any instance changes or removal from Terraform state."

	id, ok := resp.Schema.Attributes["id"].(schema.Int64Attribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated SPBM schema", "id must be an integer.")
		return
	}
	id.Optional, id.Computed, id.Required = false, false, true
	id.PlanModifiers = append(id.PlanModifiers, int64planmodifier.RequiresReplace())
	resp.Schema.Attributes["id"] = id

	areaType, ok := resp.Schema.Attributes["area_type"].(schema.StringAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated SPBM schema", "area_type must be a string.")
		return
	}
	areaType.Optional, areaType.Computed, areaType.Required = false, false, true
	areaType.PlanModifiers = append(areaType.PlanModifiers, stringplanmodifier.RequiresReplace())
	areaType.MarkdownDescription += " Planning REMOTE reads the device ISIS settings and requires a reported REMOTE area, indicating multi-area SPBM support. HOME is supported on single-area SPBM devices."
	resp.Schema.Attributes["area_type"] = areaType

	primaryVlan, ok := resp.Schema.Attributes["primary_vlan"].(schema.Int64Attribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated SPBM schema", "primary_vlan must be an integer.")
		return
	}
	primaryVlan.Validators = []validator.Int64{int64validator.Between(0, 4094)}
	primaryVlan.MarkdownDescription += " Use 0 with a single VLAN. A nonzero value requires two VLANs in configuration or state and must match one of them. Changes update in place through the VLAN-specific PUT endpoint."
	resp.Schema.Attributes["primary_vlan"] = primaryVlan

	origin, ok := resp.Schema.Attributes["origin"].(schema.StringAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated SPBM schema", "origin must be a string.")
		return
	}
	origin.Optional, origin.Computed, origin.PlanModifiers = false, true, nil
	resp.Schema.Attributes["origin"] = origin

	vlans, ok := resp.Schema.Attributes["vlans"].(schema.ListAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated SPBM schema", "vlans must be a list.")
		return
	}
	vlans.MarkdownDescription += " Before planning removal of an existing VLAN binding, delete that VLAN from the device. Planning reads the device VLAN list and rejects removal while the VLAN still exists."
	resp.Schema.Attributes["vlans"] = schema.SetAttribute{
		ElementType:         types.Int64Type,
		Optional:            vlans.Optional,
		Computed:            vlans.Computed,
		Description:         vlans.Description,
		MarkdownDescription: vlans.MarkdownDescription + " Required for new HOME instances unless already available in state; forbidden for REMOTE. Configure one or two distinct B-VLANs IDs from 1 to 4094. These B-VLANs may be absent from the device when the instance is created, but must exist before IS-IS is enabled; otherwise the device reports 'SPBM Vlan must exist'. VLAN order is ignored; membership changes update in place through the VLAN-specific PUT endpoint.",
		PlanModifiers:       []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
	}

	for name, attribute := range resp.Schema.Attributes {
		switch attribute := attribute.(type) {
		case schema.BoolAttribute:
			attribute.Default = nil
			attribute.PlanModifiers = append(attribute.PlanModifiers, boolplanmodifier.UseStateForUnknown())
			resp.Schema.Attributes[name] = attribute
		case schema.StringAttribute:
			attribute.Default = nil
			if attribute.Optional && attribute.Computed {
				attribute.PlanModifiers = append(attribute.PlanModifiers, stringplanmodifier.UseStateForUnknown())
			}
			resp.Schema.Attributes[name] = attribute
		case schema.Int64Attribute:
			attribute.Default = nil
			if attribute.Optional && attribute.Computed {
				attribute.PlanModifiers = append(attribute.PlanModifiers, int64planmodifier.UseStateForUnknown())
			}
			resp.Schema.Attributes[name] = attribute
		case schema.ListAttribute:
			attribute.Default = nil
			attribute.PlanModifiers = append(attribute.PlanModifiers, listplanmodifier.UseStateForUnknown())
			resp.Schema.Attributes[name] = attribute
		}
	}
}

func (r *spbmInstanceResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (r *spbmInstanceResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var data spbmInstanceResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !data.NodeNickname.IsNull() && !data.NodeNickname.IsUnknown() && !regexp.MustCompile(`^[0-9a-fA-F]\.[0-9a-fA-F]{2}\.[0-9a-fA-F]{2}$`).MatchString(data.NodeNickname.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("node_nickname"), "Invalid SPBM node nickname", "node_nickname must be 2.5 bytes in x.xx.xx hexadecimal format, for example 1.ab.cd.")
	}
	if data.AreaType.IsNull() || data.AreaType.IsUnknown() {
		return
	}
	if data.AreaType.ValueString() != "HOME" && data.AreaType.ValueString() != "REMOTE" {
		resp.Diagnostics.AddAttributeError(path.Root("area_type"), "Invalid ISIS area", "area_type must be HOME or REMOTE.")
		return
	}
	if data.AreaType.ValueString() == "REMOTE" {
		var configured types.Object
		resp.Diagnostics.Append(req.Config.Get(ctx, &configured)...)
		for name, value := range configured.Attributes() {
			if name != "area_type" && name != "id" && name != "node_nickname" && !value.IsNull() && !value.IsUnknown() {
				resp.Diagnostics.AddAttributeError(path.Root(name), "HOME-only ISIS setting", fmt.Sprintf("%s cannot be configured for the REMOTE area.", name))
			}
		}
		return
	}
	if data.Vlans.IsNull() || data.Vlans.IsUnknown() {
		return
	}
	for _, value := range data.Vlans.Elements() {
		if value.IsUnknown() {
			return
		}
	}
	var ids []int64
	resp.Diagnostics.Append(data.Vlans.ElementsAs(ctx, &ids, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if len(ids) < 1 || len(ids) > 2 {
		resp.Diagnostics.AddAttributeError(path.Root("vlans"), "Invalid SPBM VLANs", "Configure one or two VLAN IDs for HOME.")
	}
	for index, id := range ids {
		if id < 1 || id > 4094 {
			resp.Diagnostics.AddAttributeError(path.Root("vlans").AtSetValue(data.Vlans.Elements()[index]), "Invalid SPBM VLAN ID", "VLAN IDs must be from 1 to 4094.")
		}
	}
	if len(ids) == 2 && ids[0] == ids[1] {
		resp.Diagnostics.AddAttributeError(path.Root("vlans"), "Duplicate SPBM VLAN", "The two SPBM VLAN IDs must be distinct.")
	}
	if !data.PrimaryVlan.IsNull() && !data.PrimaryVlan.IsUnknown() && data.PrimaryVlan.ValueInt64() != 0 && (len(ids) != 2 || !slices.Contains(ids, data.PrimaryVlan.ValueInt64())) {
		resp.Diagnostics.AddAttributeError(path.Root("primary_vlan"), "Invalid primary SPBM VLAN", "A nonzero primary_vlan requires two VLAN IDs and must be one of them. With one VLAN, omit primary_vlan or use 0.")
	}
}

func (r *spbmInstanceResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var planned spbmInstanceResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &planned)...)
	if resp.Diagnostics.HasError() || planned.AreaType.IsNull() || planned.AreaType.IsUnknown() {
		return
	}
	if !req.State.Raw.IsNull() {
		var nickname types.String
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("node_nickname"), &nickname)...)
		if !planned.NodeNickname.IsUnknown() && !planned.NodeNickname.Equal(nickname) {
			resp.Diagnostics.AddAttributeWarning(path.Root("node_nickname"), isis.Warning, isis.WarningDetail)
		}
	}
	if planned.AreaType.ValueString() == "REMOTE" {
		var configured, resolved types.Object
		resp.Diagnostics.Append(req.Config.Get(ctx, &configured)...)
		resp.Diagnostics.Append(req.Plan.Get(ctx, &resolved)...)
		if resp.Diagnostics.HasError() {
			return
		}
		attributes := resolved.Attributes()
		for name, value := range configured.Attributes() {
			if name != "area_type" && name != "id" && name != "node_nickname" && !value.IsNull() && !attributes[name].IsNull() && !attributes[name].IsUnknown() {
				resp.Diagnostics.AddAttributeError(path.Root(name), "HOME-only ISIS setting", fmt.Sprintf("%s cannot be configured for the REMOTE area.", name))
			}
		}
		if resp.Diagnostics.HasError() || r.client == nil {
			return
		}
		var areas []struct {
			AreaType string `json:"areaType"`
		}
		if err := r.client.Do(ctx, http.MethodGet, isisPath, nil, &areas); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("area_type"), "Cannot verify multi-area SPBM support", "Unable to read ISIS areas from the device: "+err.Error())
			return
		}
		for _, area := range areas {
			if area.AreaType == "REMOTE" {
				return
			}
		}
		resp.Diagnostics.AddAttributeError(path.Root("area_type"), "Multi-area SPBM is not supported", "The device does not report a REMOTE area in its ISIS settings. Configure area_type = HOME on single-area SPBM devices.")
		return
	}
	if planned.AreaType.ValueString() != "HOME" {
		return
	}
	var vlans types.Set
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("vlans"), &vlans)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if vlans.IsNull() && !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("vlans"), &vlans)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	if vlans.IsUnknown() {
		return
	}
	if vlans.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("vlans"), "Missing SPBM VLANs", "HOME instances require one or two VLAN IDs in configuration or state.")
		return
	}
	r.validateRemovedVlans(ctx, req, planned, resp)
	if resp.Diagnostics.HasError() {
		return
	}
	if planned.PrimaryVlan.IsNull() || planned.PrimaryVlan.IsUnknown() || planned.PrimaryVlan.ValueInt64() == 0 {
		return
	}
	if len(vlans.Elements()) != 2 {
		resp.Diagnostics.AddAttributeError(path.Root("primary_vlan"), "Invalid primary SPBM VLAN", "A nonzero primary_vlan requires two VLAN IDs in configuration or state.")
		return
	}
	for _, value := range vlans.Elements() {
		if value.IsUnknown() {
			return
		}
	}
	var ids []int64
	resp.Diagnostics.Append(vlans.ElementsAs(ctx, &ids, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !slices.Contains(ids, planned.PrimaryVlan.ValueInt64()) {
		resp.Diagnostics.AddAttributeError(path.Root("primary_vlan"), "Invalid primary SPBM VLAN", "A nonzero primary_vlan must be one of the two VLAN IDs in configuration or state.")
	}
}

func (r *spbmInstanceResource) validateRemovedVlans(ctx context.Context, req resource.ModifyPlanRequest, planned spbmInstanceResourceModel, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || r.client == nil || planned.Vlans.IsNull() || planned.Vlans.IsUnknown() || planned.Id.IsNull() || planned.Id.IsUnknown() {
		return
	}
	var saved spbmInstanceResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &saved)...)
	if resp.Diagnostics.HasError() || !planned.Id.Equal(saved.Id) || !planned.AreaType.Equal(saved.AreaType) || saved.Vlans.IsNull() || saved.Vlans.IsUnknown() {
		return
	}
	for _, value := range append(planned.Vlans.Elements(), saved.Vlans.Elements()...) {
		if value.IsNull() || value.IsUnknown() {
			return
		}
	}
	var desired, prior []int64
	resp.Diagnostics.Append(planned.Vlans.ElementsAs(ctx, &desired, false)...)
	resp.Diagnostics.Append(saved.Vlans.ElementsAs(ctx, &prior, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var removed []int64
	for _, id := range prior {
		if !slices.Contains(desired, id) {
			removed = append(removed, id)
		}
	}
	if len(removed) == 0 {
		return
	}
	var deviceVlans []struct {
		ID *int64 `json:"id"`
	}
	if err := r.client.Do(ctx, http.MethodGet, "/v0/configuration/vlan", nil, &deviceVlans); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("vlans"), "Cannot verify removed SPBM VLANs", "Unable to read device VLANs: "+err.Error())
		return
	}
	if deviceVlans == nil {
		resp.Diagnostics.AddAttributeError(path.Root("vlans"), "Cannot verify removed SPBM VLANs", "The device response does not contain a VLAN array.")
		return
	}
	for _, vlan := range deviceVlans {
		if vlan.ID == nil {
			resp.Diagnostics.AddAttributeError(path.Root("vlans"), "Cannot verify removed SPBM VLANs", "The device VLAN list contains an entry without a non-null id.")
			return
		}
		if slices.Contains(removed, *vlan.ID) {
			resp.Diagnostics.AddAttributeError(path.Root("vlans"), "Cannot remove SPBM VLAN binding", fmt.Sprintf("VLAN %d still exists on the device. Delete it before de-associating it from the SPBM instance. The device would reject the update with: Delete VLAN before de-associate VLAN from SPBM instance.", *vlan.ID))
		}
	}
}

func (r *spbmInstanceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	// It changes settings of IS-IS areas, for which IS-IS may be disabled.
	defer isis.Lock(r.client)()
	var planned spbmInstanceResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &planned)...)
	wanted := spbmKnownValues(ctx, req.Plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	area, id := planned.AreaType.ValueString(), planned.Id.ValueInt64()
	requestPath := isisPath + "/" + strconv.FormatInt(id, 10)
	var configured types.Object
	resp.Diagnostics.Append(req.Config.Get(ctx, &configured)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.checkConfigMode(ctx, "creating", &resp.Diagnostics) {
		return
	}
	body := make(map[string]any)
	for name, value := range configured.Attributes() {
		if value.IsNull() || name == "origin" || name == "area_type" || name == "id" {
			continue
		}
		body[spbmAttributeNames[name]] = wanted[name]
	}
	areas, err := readSpbmAreas(ctx, r.client, requestPath)
	var current map[string]any
	if err == nil {
		current, err = selectSpbmArea(areas, area)
	}
	missing := client.NotFound(err) || errors.Is(err, errSpbmAreaMissing)
	if err != nil && !missing {
		resp.Diagnostics.AddError("Error reading current SPBM instance", err.Error())
		return
	}
	if area == "REMOTE" && missing && len(areas) == 0 {
		resp.Diagnostics.AddError("Missing HOME SPBM instance", "REMOTE settings require an existing HOME instance with the same id. Create or import the HOME instance first.")
		return
	}
	method, mutationPath := http.MethodPatch, requestPath+"/areas/"+area
	if area == "HOME" && missing {
		method, mutationPath = http.MethodPost, isisPath+"/areas/"+area
		body["id"] = id
	} else {
		for _, name := range []string{"vlans", "primaryVlan"} {
			if planned, found := body[name]; found && current != nil {
				equal := spbmValuesEqual(planned, current[name])
				if name == "vlans" {
					equal = spbmVLANsEqual(planned, current[name])
				}
				if !equal {
					resp.Diagnostics.AddError("SPBM instance VLAN binding mismatch", "The existing instance's VLAN bindings do not match configuration. Import its existing binding before updating vlans or primary_vlan through the VLAN-specific PUT endpoint.")
					return
				}
			}
			delete(body, name)
		}
		for name, value := range body {
			if spbmValuesEqual(value, current[name]) {
				delete(body, name)
			}
		}
	}
	if len(body) != 0 || missing {
		body["areaType"] = area
		if method == http.MethodPatch {
			err = isis.Patch(ctx, r.client, mutationPath, body, current)
		} else {
			err = r.client.Do(ctx, method, mutationPath, body, nil)
		}
		if err != nil {
			resp.Diagnostics.AddError("Error creating SPBM instance", err.Error())
			return
		}
		checkpoint := make(map[string]any)
		for name, value := range current {
			checkpoint[name] = value
		}
		for name, value := range body {
			checkpoint[name] = value
		}
		values, _ := spbmTerraformValues(checkpoint).(map[string]any)
		values["area_type"], values["id"] = area, id
		if spbmVLANsEqual(values["vlans"], wanted["vlans"]) {
			values["vlans"] = wanted["vlans"]
		}
		spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
		areas, err = readSpbmAreas(ctx, r.client, requestPath)
		if err == nil {
			current, err = selectSpbmArea(areas, area)
		}
		if err != nil {
			resp.Diagnostics.AddError("Error refreshing SPBM instance after mutation", err.Error())
			return
		}
	}
	values, _ := spbmTerraformValues(current).(map[string]any)
	values["area_type"], values["id"] = area, id
	if spbmVLANsEqual(values["vlans"], wanted["vlans"]) {
		values["vlans"] = wanted["vlans"]
	}
	spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
}

func (r *spbmInstanceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	wanted := spbmKnownValues(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	area, areaOK := wanted["area_type"].(string)
	id, idOK := wanted["id"].(int64)
	if !areaOK || (area != "HOME" && area != "REMOTE") || !idOK || id < 1 || id > 100 {
		resp.Diagnostics.AddError("Invalid SPBM instance identity", "area_type must be HOME or REMOTE and id must be a known integer from 1 to 100.")
		return
	}
	areas, err := readSpbmAreas(ctx, r.client, isisPath+"/"+strconv.FormatInt(id, 10))
	var current map[string]any
	if err == nil {
		current, err = selectSpbmArea(areas, area)
	}
	if client.NotFound(err) || errors.Is(err, errSpbmAreaMissing) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading SPBM instance", err.Error())
		return
	}
	values, _ := spbmTerraformValues(current).(map[string]any)
	values["area_type"], values["id"] = area, id
	if spbmVLANsEqual(values["vlans"], wanted["vlans"]) {
		values["vlans"] = wanted["vlans"]
	}
	spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
}

func (r *spbmInstanceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	// It changes settings of IS-IS areas, for which IS-IS may be disabled.
	defer isis.Lock(r.client)()
	var planned spbmInstanceResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &planned)...)
	wanted := spbmKnownValues(ctx, req.Plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	area, id := planned.AreaType.ValueString(), planned.Id.ValueInt64()
	requestPath := isisPath + "/" + strconv.FormatInt(id, 10)
	var configured types.Object
	resp.Diagnostics.Append(req.Config.Get(ctx, &configured)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.checkConfigMode(ctx, "updating", &resp.Diagnostics) {
		return
	}
	body := make(map[string]any)
	for name, value := range configured.Attributes() {
		if value.IsNull() || name == "origin" || name == "area_type" || name == "id" {
			continue
		}
		body[spbmAttributeNames[name]] = wanted[name]
	}
	areas, err := readSpbmAreas(ctx, r.client, requestPath)
	var current map[string]any
	if err == nil {
		current, err = selectSpbmArea(areas, area)
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading current SPBM instance", err.Error())
		return
	}
	vlanBody := make(map[string]any)
	vlanChanged := false
	for _, name := range []string{"vlans", "primaryVlan"} {
		if desired, found := body[name]; found {
			vlanBody[name] = desired
			equal := spbmValuesEqual(desired, current[name])
			if name == "vlans" {
				equal = spbmVLANsEqual(desired, current[name])
			}
			if !equal {
				vlanChanged = true
			}
		} else if value, found := current[name]; found {
			vlanBody[name] = value
		}
		delete(body, name)
	}
	if vlanChanged {
		if err := r.client.Do(ctx, http.MethodPut, requestPath+"/areas/"+area+"/vlans", vlanBody, nil); err != nil {
			resp.Diagnostics.AddError("Error updating SPBM instance VLAN bindings", err.Error())
			return
		}
		for name, value := range vlanBody {
			current[name] = value
		}
		values, _ := spbmTerraformValues(current).(map[string]any)
		values["area_type"], values["id"] = area, id
		spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	for name, value := range body {
		if spbmValuesEqual(value, current[name]) {
			delete(body, name)
		}
	}
	if len(body) != 0 {
		body["areaType"] = area
		if err := isis.Patch(ctx, r.client, requestPath+"/areas/"+area, body, current); err != nil {
			resp.Diagnostics.AddError("Error updating SPBM instance", err.Error())
			return
		}
		for name, value := range body {
			current[name] = value
		}
		values, _ := spbmTerraformValues(current).(map[string]any)
		values["area_type"], values["id"] = area, id
		if spbmVLANsEqual(values["vlans"], wanted["vlans"]) {
			values["vlans"] = wanted["vlans"]
		}
		spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	if vlanChanged || len(body) != 0 {
		areas, err = readSpbmAreas(ctx, r.client, requestPath)
		if err == nil {
			current, err = selectSpbmArea(areas, area)
		}
		if err != nil {
			resp.Diagnostics.AddError("Error refreshing SPBM instance after mutation", err.Error())
			return
		}
	}
	values, _ := spbmTerraformValues(current).(map[string]any)
	values["area_type"], values["id"] = area, id
	if spbmVLANsEqual(values["vlans"], wanted["vlans"]) {
		values["vlans"] = wanted["vlans"]
	}
	spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
}

func (r *spbmInstanceResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	values := spbmKnownValues(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	area, areaOK := values["area_type"].(string)
	id, idOK := values["id"].(int64)
	if !areaOK || (area != "HOME" && area != "REMOTE") || !idOK || id < 1 || id > 100 {
		resp.Diagnostics.AddError("Invalid SPBM instance identity", "area_type must be HOME or REMOTE and id must be a known integer from 1 to 100.")
		return
	}
	if !configure.Ready(r.client, &resp.Diagnostics) || !r.checkConfigMode(ctx, "deleting", &resp.Diagnostics) {
		return
	}
	// It changes settings of IS-IS areas, for which IS-IS may be disabled.
	defer isis.Lock(r.client)()
	requestPath := isisPath + "/" + strconv.FormatInt(id, 10)
	if area == "HOME" {
		if err := r.client.Do(ctx, http.MethodDelete, requestPath+"/areas/"+area, nil, nil); err != nil && !client.NotFound(err) {
			resp.Diagnostics.AddError("Error deleting fe_spbm_instance", err.Error())
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

func (r *spbmInstanceResource) checkConfigMode(ctx context.Context, operation string, diagnostics *diag.Diagnostics) bool {
	var settings spbmSettings
	if err := r.client.Do(ctx, http.MethodGet, spbmPath, nil, &settings); err != nil {
		diagnostics.AddError("Cannot verify SPBM configuration mode", "Unable to read SPBM settings from the device: "+err.Error())
		return false
	}
	if settings.SpbmConfigMode == nil {
		diagnostics.AddError("Cannot verify SPBM configuration mode", "The device SPBM settings response does not contain a non-null spbmConfigMode value.")
		return false
	}
	if !*settings.SpbmConfigMode {
		diagnostics.AddError("SPBM configuration mode is disabled", fmt.Sprintf("Enable SPBM configuration mode on the device before %s an SPBM instance.", operation))
		return false
	}
	return true
}

func (r *spbmInstanceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != 2 || (parts[0] != "HOME" && parts[0] != "REMOTE") {
		resp.Diagnostics.AddError("Invalid SPBM instance import ID", "Use AREA/ID, for example HOME/7 or REMOTE/7.")
		return
	}
	id, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || id < 1 || id > 100 {
		resp.Diagnostics.AddError("Invalid SPBM instance import ID", "The ID in AREA/ID must be an integer from 1 to 100.")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &spbmInstanceResourceModel{AreaType: types.StringValue(parts[0]), Id: types.Int64Value(id), Vlans: types.SetNull(types.Int64Type)})...)
}

var errSpbmAreaMissing = errors.New("SPBM ISIS area not found")

func spbmKnownValues(ctx context.Context, source interface {
	Get(context.Context, any) diag.Diagnostics
}, diagnostics *diag.Diagnostics) map[string]any {
	var object types.Object
	diagnostics.Append(source.Get(ctx, &object)...)
	if diagnostics.HasError() {
		return nil
	}
	result := make(map[string]any)
	for name, value := range object.Attributes() {
		if value.IsNull() || value.IsUnknown() {
			continue
		}
		switch value := value.(type) {
		case types.String:
			result[name] = value.ValueString()
		case types.Bool:
			result[name] = value.ValueBool()
		case types.Int64:
			result[name] = value.ValueInt64()
		case types.Object:
			attributes := make(map[string]any)
			for childName, child := range value.Attributes() {
				if child.IsNull() || child.IsUnknown() {
					continue
				}
				text, ok := child.(types.String)
				if !ok {
					diagnostics.AddAttributeError(path.Root(name).AtName(childName), "Unsupported SPBM setting", fmt.Sprintf("Unexpected nested attribute type %T.", child))
					return nil
				}
				attributes[childName] = text.ValueString()
			}
			result[name] = attributes
		case types.List:
			var ids []int64
			diagnostics.Append(value.ElementsAs(ctx, &ids, false)...)
			if diagnostics.HasError() {
				return nil
			}
			values := make([]any, len(ids))
			for index, id := range ids {
				values[index] = id
			}
			result[name] = values
		case types.Set:
			var ids []int64
			diagnostics.Append(value.ElementsAs(ctx, &ids, false)...)
			if diagnostics.HasError() {
				return nil
			}
			values := make([]any, len(ids))
			for index, id := range ids {
				values[index] = id
			}
			result[name] = values
		default:
			diagnostics.AddAttributeError(path.Root(name), "Unsupported SPBM setting", fmt.Sprintf("Unexpected attribute type %T.", value))
			return nil
		}
	}
	return result
}

func selectSpbmArea(areas []any, area string) (map[string]any, error) {
	var selected map[string]any
	for _, value := range areas {
		settings, ok := value.(map[string]any)
		if !ok {
			return nil, errors.New("expected per-area SPBM ISIS objects")
		}
		if settings["areaType"] == area {
			if selected != nil {
				return nil, fmt.Errorf("multiple SPBM ISIS settings objects for %s", area)
			}
			selected = settings
		}
	}
	if selected == nil {
		return nil, fmt.Errorf("%w: %s", errSpbmAreaMissing, area)
	}
	return selected, nil
}

func spbmValuesEqual(left, right any) bool {
	leftJSON, leftError := json.Marshal(left)
	rightJSON, rightError := json.Marshal(right)
	return leftError == nil && rightError == nil && bytes.Equal(leftJSON, rightJSON)
}

func spbmVLANsEqual(left, right any) bool {
	leftIDs, leftOK := left.([]any)
	rightIDs, rightOK := right.([]any)
	if !leftOK || !rightOK || len(leftIDs) != len(rightIDs) {
		return false
	}
	for _, id := range leftIDs {
		found := false
		for _, other := range rightIDs {
			if spbmValuesEqual(id, other) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
