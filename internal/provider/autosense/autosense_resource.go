// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package autosense

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	gen_rs_autosense "terraform-provider-fe/internal/provider/autosense/generated/resource_autosense"
	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
)

// autosenseBasePath is the singleton global Autosense settings endpoint.
const autosenseBasePath = "/v0/configuration/autosense"

var (
	_ resource.Resource                   = (*autosenseResource)(nil)
	_ resource.ResourceWithImportState    = (*autosenseResource)(nil)
	_ resource.ResourceWithValidateConfig = (*autosenseResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*autosenseResource)(nil)
)

// NewAutosenseResource constructs an unconfigured global Autosense resource.
func NewAutosenseResource() resource.Resource {
	return &autosenseResource{}
}

// autosenseResource owns the shared API client after provider configuration.
type autosenseResource struct {
	client *client.Client
}

// autosenseResourceModel is the generated model plus the write-only keys and
// their versions, which the generated schema does not have.
type autosenseResourceModel struct {
	gen_rs_autosense.AutosenseModel
	FabricAttachAuthKeyWo        types.String `tfsdk:"fabric_attach_auth_key_wo"`
	FabricAttachAuthKeyWoVersion types.Int64  `tfsdk:"fabric_attach_auth_key_wo_version"`
	IsisHelloAuthKeyWo           types.String `tfsdk:"isis_hello_auth_key_wo"`
	IsisHelloAuthKeyWoVersion    types.Int64  `tfsdk:"isis_hello_auth_key_wo_version"`
}

// autosenseKey describes one authentication key: where the switch reports it
// (read-only, hashed) and the write-only attribute that sets it.
type autosenseKey struct {
	name      string   // write-only attribute, e.g. fabric_attach_auth_key_wo
	reported  []string // Terraform path of the reported key object
	api       []string // API path of the key object
	privateID string   // key in the applied-hash record (private state)
}

var (
	fabricAttachKey = autosenseKey{
		name:      "fabric_attach_auth_key_wo",
		reported:  []string{"fabric_attach", "auth_key"},
		api:       []string{"fabricAttach", "authKey"},
		privateID: "fabricAttach",
	}
	isisHelloKey = autosenseKey{
		name:      "isis_hello_auth_key_wo",
		reported:  []string{"isis", "hello_auth", "key"},
		api:       []string{"isis", "helloAuth", "key"},
		privateID: "isis",
	}
	autosenseKeys = []autosenseKey{fabricAttachKey, isisHelloKey}
)

func (k autosenseKey) versionName() string { return k.name + "_version" }

// reportedPath returns the path of the reported key object, or of one of its
// attributes.
func (k autosenseKey) reportedPath(attribute ...string) path.Path {
	result := path.Root(k.reported[0])
	for _, name := range append(slices.Clone(k.reported[1:]), attribute...) {
		result = result.AtName(name)
	}
	return result
}

// emptyAutosenseResourceModel provides typed nulls for generated object values
// so sparse API responses can be written into an initially empty Create state.
func emptyAutosenseResourceModel() *autosenseResourceModel {
	return &autosenseResourceModel{
		AutosenseModel: gen_rs_autosense.AutosenseModel{
			AccessDiffservEnabled: types.BoolNull(),
			AutoMltEnabled:        types.BoolNull(),
			DataIsid:              types.Int64Null(),
			DhcpDetectionEnabled:  types.BoolNull(),
			Dot1pOverrideEnabled:  types.BoolNull(),
			Dot1xMultihost:        gen_rs_autosense.NewDot1xMultihostValueNull(),
			FabricAttach:          gen_rs_autosense.NewFabricAttachValueNull(),
			Isis:                  gen_rs_autosense.NewIsisValueNull(),
			OnboardingIsid:        types.Int64Null(),
			Voice:                 gen_rs_autosense.NewVoiceValueNull(),
			WaitInterval:          types.Int64Null(),
		},
		FabricAttachAuthKeyWo:        types.StringNull(),
		FabricAttachAuthKeyWoVersion: types.Int64Null(),
		IsisHelloAuthKeyWo:           types.StringNull(),
		IsisHelloAuthKeyWoVersion:    types.Int64Null(),
	}
}

// autosenseResourceSchema returns the resource schema, for state built
// outside a request.
func autosenseResourceSchema(ctx context.Context) resourceschema.Schema {
	var resp resource.SchemaResponse
	(&autosenseResource{}).Schema(ctx, resource.SchemaRequest{}, &resp)
	return resp.Schema
}

// Metadata sets the Terraform resource type name to fe_autosense.
func (r *autosenseResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_autosense"
}

// Schema exposes the generated global Autosense resource schema.
func (r *autosenseResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = gen_rs_autosense.AutosenseResourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Manages the global auto-sense settings of a Fabric Engine switch.\n\n" +
		"**Create adopts the switch's settings.** The settings always exist, so create sends only the configured " +
		"settings that differ from the switch, and settings left out keep their current value. Declare at most one " +
		"`fe_autosense` per switch.\n\n" +
		"**Destroy resets the settings.** They cannot be deleted, so `terraform destroy` sets them back to the values " +
		"below: the OpenAPI default where there is one, otherwise the provider's documented reset value. " +
		"`auto_mlt_enabled` is reset to `false`, the OpenAPI default, although some switches ship with it enabled. " +
		"The authentication keys are not reset. Settings the device's " +
		"release does not support are left alone.\n\n" +
		"**Release support.** `auto_mlt_enabled`, `fabric_attach.proxy.auth_force_enabled`, " +
		"`fabric_attach.proxy.ring_mgmt_cvid` and `fabric_attach.proxy.ring_mgmt_isid` require OpenAPI version " +
		"0.1.12.1 or later. Setting one of them on an older " +
		"device is an error; on read they are null.\n\n" +
		"From the OpenAPI default: `access_diffserv_enabled` = `true`, `auto_mlt_enabled` = `false`, " +
		"`dhcp_detection_enabled` = `true`, `dot1p_override_enabled` = `true`, " +
		"`fabric_attach.camera.dot1x_status` = `\"AUTO\"`, `fabric_attach.msg_auth_enabled` = `true`, " +
		"`fabric_attach.ovs.status` = `\"AUTO\"`, `fabric_attach.proxy.auth_force_enabled` = `false`, " +
		"`fabric_attach.wap_type1.status` = `\"AUTO\"`, `voice.dot1x_lldp_auth_enabled` = `false`.\n\n" +
		"No OpenAPI default, provider reset value: `data_isid` = `0`, `onboarding_isid` = `15999999`, " +
		"`wait_interval` = `35`, `dot1x_multihost.eap_mac_max` = `4`, `dot1x_multihost.mac_max` = `4`, " +
		"`dot1x_multihost.non_eap_mac_max` = `4`, `isis.l1metric` = `10`, `isis.l1metric_auto_enabled` = `true`, " +
		"`fabric_attach.camera.isid` = `0`, `fabric_attach.ovs.isid` = `0`, `fabric_attach.wap_type1.isid` = `0`, " +
		"`fabric_attach.proxy.mgmt_cvid` = `0`, `fabric_attach.proxy.mgmt_isid` = `0`, " +
		"`fabric_attach.proxy.no_auth_isid` = `0`, `fabric_attach.proxy.ring_mgmt_cvid` = `0`, " +
		"`fabric_attach.proxy.ring_mgmt_isid` = `0`, `voice.cvid` = `0`, `voice.isid` = `0`.\n\n" +
		"**Authentication keys are write-only.** Set them with `fabric_attach_auth_key_wo` and " +
		"`isis_hello_auth_key_wo` (Terraform 1.11 or later): Terraform never stores them in plan or state. " +
		"Each needs a `_wo_version`; a key is sent on create and when its version changes, so change the version " +
		"to send a new key. `fabric_attach.auth_key` and `isis.hello_auth.key` are read-only and hold what the " +
		"switch reports (a hash on Fabric Engine 9.4). If the switch reports another hash than after the provider's " +
		"last write, the key was changed on the switch: the plan shows an update and apply sends the configured key " +
		"again. Fabric Engine 9.3 reports `****`, so there a key changed on the switch is not detected.\n"

	autoMlt, ok := resp.Schema.Attributes["auto_mlt_enabled"].(resourceschema.BoolAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated AutoSense schema", "The auto_mlt_enabled attribute is not a bool attribute.")
		return
	}
	autoMlt.MarkdownDescription += " Requires OpenAPI version 0.1.12.1 or later; on an older device setting it is an error and it reads as null."
	autoMlt.Description = autoMlt.MarkdownDescription
	resp.Schema.Attributes["auto_mlt_enabled"] = autoMlt

	fabricAttach, ok := resp.Schema.Attributes["fabric_attach"].(resourceschema.SingleNestedAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated AutoSense schema", "The fabric_attach attribute is not a single nested attribute.")
		return
	}
	proxy, ok := fabricAttach.Attributes["proxy"].(resourceschema.SingleNestedAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated AutoSense schema", "The fabric_attach.proxy attribute is not a single nested attribute.")
		return
	}
	authForce, ok := proxy.Attributes["auth_force_enabled"].(resourceschema.BoolAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated AutoSense schema", "The fabric_attach.proxy.auth_force_enabled attribute is not a bool attribute.")
		return
	}
	authForce.MarkdownDescription += " Requires OpenAPI version 0.1.12.1 or later; on an older device setting it is an error and it reads as null."
	authForce.Description = authForce.MarkdownDescription
	proxy.Attributes["auth_force_enabled"] = authForce

	ringCvid, ok := proxy.Attributes["ring_mgmt_cvid"].(resourceschema.Int64Attribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated AutoSense schema", "The fabric_attach.proxy.ring_mgmt_cvid attribute is not an int64 attribute.")
		return
	}
	ringCvid.MarkdownDescription += " Requires OpenAPI version 0.1.12.1 or later; on an older device setting it is an error and it reads as null."
	ringCvid.Description = ringCvid.MarkdownDescription
	proxy.Attributes["ring_mgmt_cvid"] = ringCvid

	ringIsid, ok := proxy.Attributes["ring_mgmt_isid"].(resourceschema.Int64Attribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated AutoSense schema", "The fabric_attach.proxy.ring_mgmt_isid attribute is not an int64 attribute.")
		return
	}
	ringIsid.MarkdownDescription += " Pair `fabric_attach.proxy.ring_mgmt_isid` with `fabric_attach.proxy.ring_mgmt_cvid`. When `fabric_attach.proxy.ring_mgmt_isid` is nonzero, `fabric_attach.proxy.ring_mgmt_cvid` must also be nonzero; the device refuses a nonzero I-SID with C-VID 0."
	ringIsid.MarkdownDescription += " Requires OpenAPI version 0.1.12.1 or later; on an older device setting it is an error and it reads as null."
	ringIsid.Description = ringIsid.MarkdownDescription
	proxy.Attributes["ring_mgmt_isid"] = ringIsid

	authKey, ok := fabricAttach.Attributes["auth_key"].(resourceschema.SingleNestedAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated AutoSense schema", "The fabric_attach.auth_key attribute is not a single nested attribute.")
		return
	}
	fabricAttachKeyValue, ok := authKey.Attributes["value"].(resourceschema.StringAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated AutoSense schema", "The fabric_attach.auth_key.value attribute is not a string attribute.")
		return
	}
	fabricAttach.Attributes["auth_key"] = reportedKey(authKey, fabricAttachKey)

	isis, ok := resp.Schema.Attributes["isis"].(resourceschema.SingleNestedAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated AutoSense schema", "The isis attribute is not a single nested attribute.")
		return
	}
	metric, ok := isis.Attributes["l1metric"].(resourceschema.Int64Attribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated AutoSense schema", "The isis.l1metric attribute is not an int64 attribute.")
		return
	}
	metric.MarkdownDescription += " Set it only with `l1metric_auto_enabled = false`: while the metric is on auto, the device sets it (10) and refuses another value."
	metric.Description = metric.MarkdownDescription
	isis.Attributes["l1metric"] = metric

	helloAuth, ok := isis.Attributes["hello_auth"].(resourceschema.SingleNestedAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated AutoSense schema", "The isis.hello_auth attribute is not a single nested attribute.")
		return
	}
	key, ok := helloAuth.Attributes["key"].(resourceschema.SingleNestedAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated AutoSense schema", "The isis.hello_auth.key attribute is not a single nested attribute.")
		return
	}
	isisKeyValue, ok := key.Attributes["value"].(resourceschema.StringAttribute)
	if !ok {
		resp.Diagnostics.AddError("Invalid generated AutoSense schema", "The isis.hello_auth.key.value attribute is not a string attribute.")
		return
	}
	helloAuth.Attributes["key"] = reportedKey(key, isisHelloKey)
	helloAuth.MarkdownDescription += " The key is set with `isis_hello_auth_key_wo`, which is required with `hello_auth`: " +
		"the switch takes the key together with `type` and `key_id`."
	helloAuth.Description = helloAuth.MarkdownDescription
	isis.Attributes["hello_auth"] = helloAuth

	for _, key := range []struct {
		autosenseKey
		generated resourceschema.StringAttribute
		label     string
	}{
		{fabricAttachKey, fabricAttachKeyValue, "Fabric Attach authentication key for auto-sense ports"},
		{isisHelloKey, isisKeyValue, "IS-IS hello authentication key for auto-sense ports; requires `isis.hello_auth`"},
	} {
		resp.Schema.Attributes[key.name] = resourceschema.StringAttribute{
			Optional:  true,
			WriteOnly: true,
			Sensitive: true,
			MarkdownDescription: "The " + key.label + ", in clear text. Write-only: Terraform does not store it in plan or " +
				"state; requires Terraform 1.11 or later. Sent on create, when `" + key.versionName() + "` changes, and " +
				"when the switch reports another key than after the last apply. Requires `" + key.versionName() + "`. " +
				"Destroy does not reset the key. " + key.generated.MarkdownDescription,
			Validators: append(slices.Clone(key.generated.Validators),
				stringvalidator.AlsoRequires(path.MatchRoot(key.versionName()))),
		}
		resp.Schema.Attributes[key.versionName()] = resourceschema.Int64Attribute{
			Optional: true,
			MarkdownDescription: "Version of `" + key.name + "`. Terraform does not compare write-only values, so change " +
				"this number (for example increment it) to send a new key. Requires `" + key.name + "`.",
			Validators: []validator.Int64{int64validator.AlsoRequires(path.MatchRoot(key.name))},
		}
	}
	for _, key := range autosenseKeys {
		if keyAttribute, ok := resp.Schema.Attributes[key.name].(resourceschema.StringAttribute); ok {
			keyAttribute.Description = keyAttribute.MarkdownDescription
			resp.Schema.Attributes[key.name] = keyAttribute
		}
		if version, ok := resp.Schema.Attributes[key.versionName()].(resourceschema.Int64Attribute); ok {
			version.Description = version.MarkdownDescription
			resp.Schema.Attributes[key.versionName()] = version
		}
	}

	type attributeGroup struct {
		attributes map[string]resourceschema.Attribute
		prefix     string
	}
	attributeGroups := []attributeGroup{{attributes: resp.Schema.Attributes}}
	for len(attributeGroups) > 0 {
		group := attributeGroups[0]
		attributeGroups = attributeGroups[1:]
		for name, attribute := range group.attributes {
			attributeName := group.prefix + name
			preserveState := attribute.IsOptional() && attribute.IsComputed()
			switch typed := attribute.(type) {
			case resourceschema.BoolAttribute:
				if preserveState {
					typed.PlanModifiers = append(typed.PlanModifiers, boolplanmodifier.UseStateForUnknown())
				}
				group.attributes[name] = typed
			case resourceschema.Int64Attribute:
				switch attributeName {
				case "onboarding_isid", "data_isid", "fabric_attach.camera.isid", "fabric_attach.ovs.isid", "fabric_attach.wap_type1.isid", "fabric_attach.proxy.no_auth_isid":
					typed.MarkdownDescription += " The I-SID must already exist on the device (for example a VLAN I-SID); the device refuses one that does not."
					typed.Description = typed.MarkdownDescription
				case "voice.isid":
					typed.MarkdownDescription += " Pair `voice.isid` with `voice.cvid`. When `voice.isid` is nonzero, `voice.cvid` must also be nonzero; the device refuses a nonzero I-SID with C-VID 0."
					typed.Description = typed.MarkdownDescription
				case "fabric_attach.proxy.mgmt_isid":
					typed.MarkdownDescription += " Pair `fabric_attach.proxy.mgmt_isid` with `fabric_attach.proxy.mgmt_cvid`. When `fabric_attach.proxy.mgmt_isid` is nonzero, `fabric_attach.proxy.mgmt_cvid` must also be nonzero; the device refuses a nonzero I-SID with C-VID 0."
					typed.Description = typed.MarkdownDescription
				}
				if preserveState && attributeName != "isis.l1metric" {
					typed.PlanModifiers = append(typed.PlanModifiers, int64planmodifier.UseStateForUnknown())
				}
				group.attributes[name] = typed
			case resourceschema.StringAttribute:
				if attributeName == "fabric_attach.auth_key.value" || attributeName == "isis.hello_auth.key.value" {
					typed.Sensitive = true
				}
				if preserveState {
					typed.PlanModifiers = append(typed.PlanModifiers, stringplanmodifier.UseStateForUnknown())
				}
				group.attributes[name] = typed
			case resourceschema.SingleNestedAttribute:
				group.attributes[name] = typed
				attributeGroups = append(attributeGroups, attributeGroup{attributes: typed.Attributes, prefix: attributeName + "."})
			}
		}
	}
}

// reportedKey makes a generated key object read-only: it holds the key as the
// switch reports it, hashed, never the configured clear text.
func reportedKey(object resourceschema.SingleNestedAttribute, key autosenseKey) resourceschema.SingleNestedAttribute {
	object.Required, object.Optional, object.Computed = false, false, true
	object.Validators = nil
	object.PlanModifiers = []planmodifier.Object{objectplanmodifier.UseStateForUnknown()}
	for name, attribute := range object.Attributes {
		switch typed := attribute.(type) {
		case resourceschema.BoolAttribute:
			typed.Required, typed.Optional, typed.Computed = false, false, true
			typed.Validators = nil
			object.Attributes[name] = typed
		case resourceschema.StringAttribute:
			typed.Required, typed.Optional, typed.Computed = false, false, true
			typed.Validators = nil
			typed.Sensitive = true
			typed.MarkdownDescription = "The key as the switch reports it: a hash on Fabric Engine 9.4, `****` on 9.3."
			typed.Description = typed.MarkdownDescription
			object.Attributes[name] = typed
		}
	}
	object.MarkdownDescription += " Read-only: what the switch reports, a hash (`is_encrypted = true`) on Fabric Engine 9.4 " +
		"and `****` on 9.3. Set the key with `" + key.name + "`. A reported hash that differs from the one after the " +
		"provider's last write means the key was changed on the switch; the plan then shows an update that sends the " +
		"configured key again."
	object.Description = object.MarkdownDescription
	return object
}

// autosenseKeyAttributes are the paths of the authentication keys.
var autosenseKeyAttributes = [][]string{{"fabric_attach", "auth_key"}, {"isis", "hello_auth", "key"}}

// ValidateConfig checks that the IS-IS hello key and isis.hello_auth are set
// together: the switch takes the key with the type and key ID.
func (r *autosenseResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var helloAuth gen_rs_autosense.HelloAuthValue
	var helloKey types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("isis").AtName("hello_auth"), &helloAuth)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(isisHelloKey.name), &helloKey)...)
	if !helloAuth.IsUnknown() && !helloKey.IsUnknown() {
		switch {
		case !helloAuth.IsNull() && helloKey.IsNull():
			resp.Diagnostics.AddAttributeError(path.Root("isis").AtName("hello_auth"), "Missing IS-IS hello authentication key",
				"The switch takes the hello authentication key together with type and key_id. Set isis_hello_auth_key_wo and isis_hello_auth_key_wo_version.")
		case helloAuth.IsNull() && !helloKey.IsNull():
			resp.Diagnostics.AddAttributeError(path.Root(isisHelloKey.name), "Missing isis.hello_auth",
				"The switch takes the hello authentication key together with type and key_id. Configure isis.hello_auth with type and key_id.")
		}
	}

	autosenseISIDCVIDPairs := []struct{ isid, cvid []string }{
		{[]string{"voice", "isid"}, []string{"voice", "cvid"}},
		{[]string{"fabric_attach", "proxy", "mgmt_isid"}, []string{"fabric_attach", "proxy", "mgmt_cvid"}},
		{[]string{"fabric_attach", "proxy", "ring_mgmt_isid"}, []string{"fabric_attach", "proxy", "ring_mgmt_cvid"}},
	}
	attributePath := func(names []string) path.Path {
		result := path.Root(names[0])
		for _, name := range names[1:] {
			result = result.AtName(name)
		}
		return result
	}

	// The device refuses an I-SID with C-VID 0 for these pairs. Only a
	// configured, known C-VID is checked: a C-VID left out keeps the
	// device's value, which may be set.
	for _, pair := range autosenseISIDCVIDPairs {
		var isid, cvid types.Int64
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, attributePath(pair.isid), &isid)...)
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, attributePath(pair.cvid), &cvid)...)
		if isid.IsNull() || isid.IsUnknown() || cvid.IsNull() || cvid.IsUnknown() {
			continue
		}
		if isid.ValueInt64() != 0 && cvid.ValueInt64() == 0 {
			resp.Diagnostics.AddAttributeError(attributePath(pair.cvid), "I-SID with C-VID 0",
				fmt.Sprintf("The device refuses %s with %s = 0. Set %s to the C-VID of the I-SID, or set %s = 0.",
					attributePath(pair.isid), attributePath(pair.cvid), attributePath(pair.cvid), attributePath(pair.isid)))
		}
	}

	// The device refuses an L1 metric while the metric is on auto. An unknown
	// metric (for example from a variable or another resource) may still turn
	// out null, so only a known one is checked here; the device refuses the
	// rest at apply.
	var metric types.Int64
	var auto types.Bool
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("isis").AtName("l1metric"), &metric)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("isis").AtName("l1metric_auto_enabled"), &auto)...)
	if !metric.IsNull() && !metric.IsUnknown() && auto.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("isis").AtName("l1metric"), "l1metric with l1metric_auto_enabled",
			"The device sets the IS-IS L1 metric while l1metric_auto_enabled is true and refuses another value. "+
				"Remove l1metric, or set l1metric_auto_enabled = false.")
	}
}

// ModifyPlan plans no change when every configured value already matches the
// state. Terraform proposes null for an Optional+Computed object that is not
// configured but holds Required attributes in state (isis.hello_auth, which
// the device always returns), and the framework then marks every computed
// attribute unknown: without this, the plan after every apply would show an
// update (Device_check_results.md F-20).
func (r *autosenseResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	valueAt := func(value tftypes.Value, at *tftypes.AttributePath) tftypes.Value {
		for _, step := range at.Steps() {
			name, ok := step.(tftypes.AttributeName)
			if !ok || value.IsNull() || !value.IsKnown() {
				if !value.IsKnown() {
					return value
				}
				return tftypes.NewValue(tftypes.DynamicPseudoType, nil)
			}
			var attributes map[string]tftypes.Value
			if value.As(&attributes) != nil {
				return tftypes.NewValue(tftypes.DynamicPseudoType, nil)
			}
			if value, ok = attributes[string(name)]; !ok {
				return tftypes.NewValue(tftypes.DynamicPseudoType, nil)
			}
		}
		return value
	}
	current := req.State.Raw
	if current.IsNull() {
		if r.client == nil {
			return
		}
		settings, err := r.getSettings(ctx)
		if err != nil {
			resp.Diagnostics.AddError("Error reading autosense settings during planning", err.Error())
			return
		}
		deviceState := tfsdk.State{Schema: req.Plan.Schema}
		resp.Diagnostics.Append(r.setState(ctx, &deviceState, settings, emptyAutosenseResourceModel())...)
		if resp.Diagnostics.HasError() {
			return
		}
		current = deviceState.Raw
	}
	for _, pair := range []struct {
		parent        []string
		first, second string
	}{
		{[]string{"voice"}, "isid", "cvid"},
		{[]string{"fabric_attach", "proxy"}, "mgmt_isid", "mgmt_cvid"},
		{[]string{"fabric_attach", "proxy"}, "ring_mgmt_isid", "ring_mgmt_cvid"},
		{[]string{"isis"}, "l1metric", "l1metric_auto_enabled"},
	} {
		firstPath, secondPath := tftypes.NewAttributePath(), tftypes.NewAttributePath()
		diagnosticPath := path.Root(pair.parent[0])
		for index, name := range pair.parent {
			firstPath = firstPath.WithAttributeName(name)
			secondPath = secondPath.WithAttributeName(name)
			if index > 0 {
				diagnosticPath = diagnosticPath.AtName(name)
			}
		}
		firstPath = firstPath.WithAttributeName(pair.first)
		secondPath = secondPath.WithAttributeName(pair.second)
		configuredFirst := valueAt(req.Config.Raw, firstPath)
		configuredSecond := valueAt(req.Config.Raw, secondPath)
		if configuredFirst.IsNull() && (pair.first == "l1metric" || configuredSecond.IsNull()) {
			continue
		}
		first := valueAt(req.Plan.Raw, firstPath)
		if configuredFirst.IsNull() {
			first = valueAt(current, firstPath)
		}
		second := valueAt(req.Plan.Raw, secondPath)
		if configuredSecond.IsNull() {
			second = valueAt(current, secondPath)
		}
		if first.IsNull() || !first.IsKnown() || second.IsNull() || !second.IsKnown() {
			continue
		}
		if pair.first == "l1metric" {
			var auto bool
			if err := second.As(&auto); err != nil {
				resp.Diagnostics.AddError("Error planning autosense settings", err.Error())
				return
			}
			if auto {
				resp.Diagnostics.AddAttributeError(diagnosticPath.AtName(pair.first), "l1metric with l1metric_auto_enabled",
					"The effective l1metric_auto_enabled value is true. Remove l1metric, or set l1metric_auto_enabled = false.")
			}
		} else if !first.Equal(tftypes.NewValue(tftypes.Number, 0)) && second.Equal(tftypes.NewValue(tftypes.Number, 0)) {
			resp.Diagnostics.AddAttributeError(diagnosticPath.AtName(pair.second), "I-SID with C-VID 0",
				fmt.Sprintf("The effective %s is nonzero while %s is 0. Configure a nonzero C-VID, or set the I-SID to 0.",
					diagnosticPath.AtName(pair.first), diagnosticPath.AtName(pair.second)))
		}
	}
	if resp.Diagnostics.HasError() || req.State.Raw.IsNull() {
		return
	}
	var configuredValuesMatch func(config, state tftypes.Value) bool
	configuredValuesMatch = func(config, state tftypes.Value) bool {
		if config.IsNull() {
			return true
		}
		if !config.IsKnown() || state.IsNull() || !state.IsKnown() {
			return false
		}
		if config.Type().Is(tftypes.Object{}) {
			var configured, stored map[string]tftypes.Value
			if config.As(&configured) != nil || state.As(&stored) != nil {
				return false
			}
			for name, value := range configured {
				if strings.HasSuffix(name, "_wo") {
					// Write-only: never in state, and never a change by itself.
					continue
				}
				storedValue, ok := stored[name]
				if !ok || !configuredValuesMatch(value, storedValue) {
					return false
				}
			}
			return true
		}
		return config.Equal(state)
	}
	if configuredValuesMatch(req.Config.Raw, req.State.Raw) {
		resp.Plan.Raw = req.State.Raw
		r.planChangedKeys(ctx, req, resp)
		return
	}
	metricPath := tftypes.NewAttributePath().WithAttributeName("isis").WithAttributeName("l1metric")
	autoPath := tftypes.NewAttributePath().WithAttributeName("isis").WithAttributeName("l1metric_auto_enabled")
	configuredAuto := valueAt(req.Config.Raw, autoPath)
	autoChanges := !configuredAuto.IsNull() && !configuredAuto.Equal(valueAt(req.State.Raw, autoPath))
	plan, err := tftypes.Transform(req.Plan.Raw, func(at *tftypes.AttributePath, value tftypes.Value) (tftypes.Value, error) {
		if value.IsKnown() || !valueAt(req.Config.Raw, at).IsNull() || (autoChanges && at.Equal(metricPath)) {
			return value, nil
		}
		stored := valueAt(req.State.Raw, at)
		if !stored.IsKnown() || !stored.Type().Equal(value.Type()) {
			return value, nil
		}
		return stored, nil
	})
	if err != nil {
		resp.Diagnostics.AddError("Error planning autosense settings", err.Error())
		return
	}
	resp.Plan.Raw = plan
	r.planChangedKeys(ctx, req, resp)
}

// planChangedKeys marks the reported value of each key that apply will send
// as unknown: the switch then reports a new hash. A key is sent when its
// version changes, when the switch reports another hash than after the
// provider's last write (the key was changed on the switch, which plans an
// update), and, for the IS-IS key, whenever isis.hello_auth is sent.
func (r *autosenseResource) planChangedKeys(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	// Only an existing resource has a reported key that can go stale.
	if req.State.Raw.IsNull() || req.Config.Schema == nil {
		return
	}
	applied, diagnostics := readAppliedKeys(ctx, req.Private)
	resp.Diagnostics.Append(diagnostics...)
	changed := func(attributePath path.Path) bool {
		var planned, stored attr.Value
		resp.Diagnostics.Append(resp.Plan.GetAttribute(ctx, attributePath, &planned)...)
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, attributePath, &stored)...)
		return planned != nil && stored != nil && !planned.Equal(stored)
	}
	for _, key := range autosenseKeys {
		var configured types.String
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(key.name), &configured)...)
		if configured.IsNull() {
			continue
		}
		send := changed(path.Root(key.versionName()))
		if key.name == isisHelloKey.name {
			helloAuth := path.Root("isis").AtName("hello_auth")
			send = send || changed(helloAuth.AtName("type")) || changed(helloAuth.AtName("key_id"))
		}
		if keyChanged(ctx, req.State, key, applied) {
			send = true
			resp.Diagnostics.AddAttributeWarning(key.reportedPath(), "Authentication key changed on the switch",
				fmt.Sprintf("The switch reports another %s than after the last apply. Apply sends the configured %s again.",
					strings.Join(key.reported, "."), key.name))
		}
		if !send {
			continue
		}
		var unknown attr.Value = gen_rs_autosense.NewAuthKeyValueUnknown()
		if key.name == isisHelloKey.name {
			unknown = gen_rs_autosense.NewKeyValueUnknown()
		}
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, key.reportedPath(), unknown)...)
	}
}

// appliedKeysPrivateKey is the private-state key of appliedKeys.
const appliedKeysPrivateKey = "applied_key_hashes"

// appliedKeys maps autosenseKey.privateID to the key hash the switch
// reported after the provider last sent that key.
type appliedKeys map[string]string

// isNil reports whether value is nil, also a nil pointer in an interface:
// requests built outside Terraform (unit tests) carry no private state.
func isNil(value any) bool {
	if value == nil {
		return true
	}
	reflected := reflect.ValueOf(value)
	return reflected.Kind() == reflect.Pointer && reflected.IsNil()
}

type privateState interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

func readAppliedKeys(ctx context.Context, private privateState) (appliedKeys, diag.Diagnostics) {
	applied := appliedKeys{}
	if isNil(private) {
		return applied, nil
	}
	raw, diagnostics := private.GetKey(ctx, appliedKeysPrivateKey)
	if diagnostics.HasError() || len(raw) == 0 {
		return applied, diagnostics
	}
	if err := json.Unmarshal(raw, &applied); err != nil {
		// Unreadable: start over, as after an import.
		return appliedKeys{}, diagnostics
	}
	return applied, diagnostics
}

type attributeGetter interface {
	GetAttribute(ctx context.Context, p path.Path, target interface{}) diag.Diagnostics
}

// reportedHash returns the key value the switch reported, as kept in state.
// An unreadable value counts as none: there is then nothing to compare.
func reportedHash(ctx context.Context, state attributeGetter, key autosenseKey) string {
	var value types.String
	if diagnostics := state.GetAttribute(ctx, key.reportedPath("value"), &value); diagnostics.HasError() {
		return ""
	}
	return value.ValueString()
}

// keyChanged reports whether the switch reports another hash for key than
// after the provider's last write. Without a record (after an import or
// before the key was first sent) there is nothing to compare.
func keyChanged(ctx context.Context, state attributeGetter, key autosenseKey, applied appliedKeys) bool {
	recorded, ok := applied[key.privateID]
	if !ok || recorded == "" {
		return false
	}
	reported := reportedHash(ctx, state, key)
	return reported != "" && reported != recorded
}

// ImportState adopts the singleton settings using the import ID "global".
func (r *autosenseResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID != "global" {
		resp.Diagnostics.AddError("Invalid AutoSense import ID",
			"The global AutoSense resource requires the import ID to be exactly \"global\". Example: terraform import fe_autosense.example global")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, emptyAutosenseResourceModel())...)
}

// Configure stores the provider's shared Fabric Engine API client.
func (r *autosenseResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

// requestBody converts configured scalar and generated nested values into the
// camelCase API payload while omitting null and unknown attributes.
func (r *autosenseResource) requestBody(ctx context.Context, model *autosenseResourceModel) (map[string]any, diag.Diagnostics) {
	type terraformObjectValue interface {
		ToObjectValue(context.Context) (basetypes.ObjectValue, diag.Diagnostics)
	}
	var apiValue func(value attr.Value) (any, bool, diag.Diagnostics)
	apiObject := func(value basetypes.ObjectValue, diagnostics diag.Diagnostics) (any, bool, diag.Diagnostics) {
		if value.IsNull() || value.IsUnknown() {
			return nil, false, diagnostics
		}
		result := make(map[string]any)
		for name, attributeValue := range value.Attributes() {
			converted, present, valueDiagnostics := apiValue(attributeValue)
			diagnostics.Append(valueDiagnostics...)
			if present {
				result[terraformNameToAPI(name)] = converted
			}
		}
		return result, true, diagnostics
	}
	apiValue = func(value attr.Value) (any, bool, diag.Diagnostics) {
		var diagnostics diag.Diagnostics
		if value == nil || value.IsNull() || value.IsUnknown() {
			return nil, false, diagnostics
		}
		switch typed := value.(type) {
		case basetypes.BoolValue:
			return typed.ValueBool(), true, diagnostics
		case basetypes.Int64Value:
			return typed.ValueInt64(), true, diagnostics
		case basetypes.StringValue:
			return typed.ValueString(), true, diagnostics
		case basetypes.ObjectValue:
			return apiObject(typed, diagnostics)
		case terraformObjectValue:
			objectValue, objectDiagnostics := typed.ToObjectValue(ctx)
			diagnostics.Append(objectDiagnostics...)
			if diagnostics.HasError() {
				return nil, false, diagnostics
			}
			return apiObject(objectValue, diagnostics)
		default:
			diagnostics.AddError("Unsupported autosense value", fmt.Sprintf("cannot convert %T to an API request value", value))
			return nil, false, diagnostics
		}
	}
	values := map[string]attr.Value{
		"accessDiffservEnabled": model.AccessDiffservEnabled,
		"autoMltEnabled":        model.AutoMltEnabled,
		"dataIsid":              model.DataIsid,
		"dhcpDetectionEnabled":  model.DhcpDetectionEnabled,
		"dot1pOverrideEnabled":  model.Dot1pOverrideEnabled,
		"dot1xMultihost":        model.Dot1xMultihost,
		"fabricAttach":          model.FabricAttach,
		"isis":                  model.Isis,
		"onboardingIsid":        model.OnboardingIsid,
		"voice":                 model.Voice,
		"waitInterval":          model.WaitInterval,
	}
	body := make(map[string]any)
	var diagnostics diag.Diagnostics
	for name, value := range values {
		converted, present, valueDiagnostics := apiValue(value)
		diagnostics.Append(valueDiagnostics...)
		if present {
			body[name] = converted
		}
	}
	return body, diagnostics
}

// autosenseSettingsDiff returns the settings in defaults that existing does
// not already have, sending authentication objects whole when they differ.
func autosenseSettingsDiff(defaults, existing map[string]any) map[string]any {
	atomicSettings := map[string]bool{"authKey": true, "helloAuth": true}
	var settingMatches func(configured, existing any) bool
	settingMatches = func(configured, existing any) bool {
		switch configuredValue := configured.(type) {
		case map[string]any:
			existingValue, ok := existing.(map[string]any)
			if !ok {
				return false
			}
			for name, value := range configuredValue {
				stored, ok := existingValue[name]
				if !ok || !settingMatches(value, stored) {
					return false
				}
			}
			return true
		case bool:
			existingValue, ok := existing.(bool)
			return ok && configuredValue == existingValue
		case int64:
			switch existingValue := existing.(type) {
			case json.Number:
				value, err := existingValue.Int64()
				return err == nil && configuredValue == value
			case int64:
				return configuredValue == existingValue
			default:
				return false
			}
		case string:
			existingValue, ok := existing.(string)
			return ok && configuredValue == existingValue
		default:
			return false
		}
	}
	diff := make(map[string]any)
	for name, defaultValue := range defaults {
		existingValue, ok := existing[name]
		if ok && settingMatches(defaultValue, existingValue) {
			continue
		}

		defaultObject, defaultIsObject := defaultValue.(map[string]any)
		existingObject, existingIsObject := existingValue.(map[string]any)
		if defaultIsObject && existingIsObject && !atomicSettings[name] {
			nestedDiff := autosenseSettingsDiff(defaultObject, existingObject)
			if len(nestedDiff) != 0 {
				diff[name] = nestedDiff
			}
			continue
		}

		diff[name] = defaultValue
	}
	return diff
}

// terraformNameToAPI converts snake_case Terraform names to lower camelCase,
// using explicit overrides for acronym fields that generic conversion misses.
func terraformNameToAPI(name string) string {
	for apiName, terraformName := range terraformAttributeNameOverrides {
		if terraformName == name {
			return apiName
		}
	}
	parts := strings.Split(name, "_")
	for index := 1; index < len(parts); index++ {
		if parts[index] != "" {
			parts[index] = strings.ToUpper(parts[index][:1]) + parts[index][1:]
		}
	}
	return strings.Join(parts, "")
}

// getSettings fetches the raw API representation of global Autosense settings.
func (r *autosenseResource) getSettings(ctx context.Context) (map[string]any, error) {
	var settings map[string]any
	if err := r.client.Do(ctx, http.MethodGet, autosenseBasePath, nil, &settings); err != nil {
		return nil, err
	}
	return settings, nil
}

// minimumVersion is the oldest OpenAPI application version that supports an
// attribute. The provider sees only that version, not the Fabric Engine
// release, so diagnostics name the OpenAPI version only.
type minimumVersion struct {
	components []int
}

func (m minimumVersion) String() string {
	parts := make([]string, len(m.components))
	for i, component := range m.components {
		parts[i] = strconv.Itoa(component)
	}
	return strings.Join(parts, ".")
}

// requirement describes the minimum in a diagnostic.
func (m minimumVersion) requirement() string {
	return "OpenAPI version " + m.String() + " or later"
}

var (
	// The Fabric Attach proxy fields authForceEnabled, ringMgmtCvid and
	// ringMgmtIsid need OpenAPI 0.1.12.1.
	proxyMinimumVersion = minimumVersion{components: []int{0, 1, 12, 1}}
	// autoMltEnabled was introduced with OpenAPI 0.1.12.1 too. It is not in
	// Fabric Engine 9.3.1 (OpenAPI 0.1.11.10); a 9.3.2 switch (OpenAPI
	// 0.1.12.4) has it (Device_check_results.md run 3, F-16).
	autoMltMinimumVersion = minimumVersion{components: []int{0, 1, 12, 1}}
)

// versionedSettings removes the attributes the device's OpenAPI version does
// not support. With reject, a removed non-null value is an error.
func (r *autosenseResource) versionedSettings(settings map[string]any, reject bool) diag.Diagnostics {
	var diagnostics diag.Diagnostics
	version := r.client.OpenapiVersion()
	if version == "" && !reject {
		return diagnostics
	}
	var components []int
	for _, component := range strings.Split(version, ".") {
		number, err := strconv.Atoi(component)
		if err != nil || number < 0 {
			components = nil
			break
		}
		components = append(components, number)
	}
	valid := len(components) == 4
	remove := func(object map[string]any, name string, attributePath path.Path, minimum minimumVersion) {
		if valid && slices.Compare(components, minimum.components) >= 0 {
			return
		}
		if value, exists := object[name]; exists && value != nil {
			if reject {
				detail := fmt.Sprintf("This attribute requires %s; the device reports %q. Leave this attribute null or omit it.", minimum.requirement(), version)
				if !valid {
					detail = fmt.Sprintf("Cannot determine support for this attribute from OpenAPI version %q. A known version is required: %s.", version, minimum.requirement())
				}
				diagnostics.AddAttributeError(attributePath, "Unsupported AutoSense attribute", detail)
			}
		}
		delete(object, name)
	}
	remove(settings, "autoMltEnabled", path.Root("auto_mlt_enabled"), autoMltMinimumVersion)
	if fabricAttach, ok := settings["fabricAttach"].(map[string]any); ok {
		if proxy, ok := fabricAttach["proxy"].(map[string]any); ok {
			for _, field := range []struct{ api, terraform string }{
				{"authForceEnabled", "auth_force_enabled"},
				{"ringMgmtCvid", "ring_mgmt_cvid"},
				{"ringMgmtIsid", "ring_mgmt_isid"},
			} {
				remove(proxy, field.api, path.Root("fabric_attach").AtName("proxy").AtName(field.terraform), proxyMinimumVersion)
			}
			if len(proxy) == 0 {
				delete(fabricAttach, "proxy")
			}
		}
	}
	return diagnostics
}

// setState converts a raw API response into the whole fe_autosense state and
// writes it once, so a conversion error leaves the state unchanged. The keys
// are stored as the switch reports them (hashed); prior is the plan or state
// being refreshed, and its key versions are kept. Write-only keys are never
// stored.
func (r *autosenseResource) setState(ctx context.Context, state *tfsdk.State, settings map[string]any, prior *autosenseResourceModel) diag.Diagnostics {
	var diagnostics diag.Diagnostics
	r.versionedSettings(settings, false)
	values := terraformAttributeMap(settings)
	for name, version := range map[string]types.Int64{
		fabricAttachKey.versionName(): prior.FabricAttachAuthKeyWoVersion,
		isisHelloKey.versionName():    prior.IsisHelloAuthKeyWoVersion,
	} {
		if !version.IsNull() && !version.IsUnknown() {
			values[name] = version.ValueInt64()
		}
	}
	schema := state.Schema
	if schema == nil {
		schema = autosenseResourceSchema(ctx)
		state.Schema = schema
	}
	autosenseSetState(ctx, state, schema.Type(), values, &diagnostics)
	return diagnostics
}

// withoutKeys removes the key objects from a request body built from a
// model: in a model they are what the switch reported, never what to send.
func withoutKeys(body map[string]any) map[string]any {
	for _, key := range autosenseKeys {
		parent := body
		for _, name := range key.api[:len(key.api)-1] {
			next, ok := parent[name].(map[string]any)
			if !ok {
				parent = nil
				break
			}
			parent = next
		}
		if parent != nil {
			delete(parent, key.api[len(key.api)-1])
		}
	}
	return body
}

// addKeys adds the configured write-only keys to body: a key in send, and the
// IS-IS key whenever body holds isis.helloAuth, which the switch takes whole.
// planned supplies the hello-auth type and key ID.
func addKeys(ctx context.Context, body map[string]any, config *autosenseResourceModel, planned attributeGetter, send map[string]bool) diag.Diagnostics {
	var diagnostics diag.Diagnostics
	object := func(parent map[string]any, name string) map[string]any {
		child, ok := parent[name].(map[string]any)
		if !ok {
			child = map[string]any{}
			parent[name] = child
		}
		return child
	}
	clearText := func(value types.String) map[string]any {
		return map[string]any{"isEncrypted": false, "value": value.ValueString()}
	}
	if send[fabricAttachKey.name] && !config.FabricAttachAuthKeyWo.IsNull() {
		object(body, "fabricAttach")["authKey"] = clearText(config.FabricAttachAuthKeyWo)
	}
	isis, _ := body["isis"].(map[string]any)
	_, helloAuthSent := isis["helloAuth"]
	if (!send[isisHelloKey.name] && !helloAuthSent) || config.IsisHelloAuthKeyWo.IsNull() {
		return diagnostics
	}
	var helloType types.String
	var keyID types.Int64
	diagnostics.Append(planned.GetAttribute(ctx, path.Root("isis").AtName("hello_auth").AtName("type"), &helloType)...)
	diagnostics.Append(planned.GetAttribute(ctx, path.Root("isis").AtName("hello_auth").AtName("key_id"), &keyID)...)
	if diagnostics.HasError() {
		return diagnostics
	}
	if helloType.IsNull() || helloType.IsUnknown() || keyID.IsNull() || keyID.IsUnknown() {
		diagnostics.AddAttributeError(path.Root("isis").AtName("hello_auth"), "Unknown IS-IS hello authentication",
			"isis.hello_auth type and key_id must be known to send the hello authentication key.")
		return diagnostics
	}
	object(body, "isis")["helloAuth"] = map[string]any{
		"type":  helloType.ValueString(),
		"keyId": keyID.ValueInt64(),
		"key":   clearText(config.IsisHelloAuthKeyWo),
	}
	return diagnostics
}

// recordKeys stores in private state the hash the switch now reports for each
// key that was sent, keeping the record of the others.
func recordKeys(ctx context.Context, private interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}, applied appliedKeys, state attributeGetter, sent map[string]bool) diag.Diagnostics {
	var diagnostics diag.Diagnostics
	if isNil(private) {
		return diagnostics
	}
	for _, key := range autosenseKeys {
		if sent[key.name] {
			applied[key.privateID] = reportedHash(ctx, state, key)
		}
	}
	raw, err := json.Marshal(applied)
	if err != nil {
		diagnostics.AddError("Error recording authentication keys", err.Error())
		return diagnostics
	}
	return private.SetKey(ctx, appliedKeysPrivateKey, raw)
}

// sentKeys reports which keys body sends.
func sentKeys(body map[string]any) map[string]bool {
	sent := map[string]bool{}
	for _, key := range autosenseKeys {
		var value any = body
		for _, name := range key.api {
			object, ok := value.(map[string]any)
			if !ok {
				value = nil
				break
			}
			value = object[name]
		}
		sent[key.name] = value != nil
	}
	return sent
}

// read fetches the settings and writes them to state, keeping prior's keys. An error is the GET's; diagnostics are conversion errors.
func (r *autosenseResource) read(ctx context.Context, state *tfsdk.State, prior *autosenseResourceModel) (diag.Diagnostics, error) {
	settings, err := r.getSettings(ctx)
	if err != nil {
		return nil, err
	}
	return r.setState(ctx, state, settings, prior), nil
}

// Create adopts matching singleton settings or applies the plan with PATCH.
func (r *autosenseResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config autosenseResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	// Write-only keys are only in the configuration, never in the plan.
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	body, diagnostics := r.requestBody(ctx, &plan)
	resp.Diagnostics.Append(diagnostics...)
	if resp.Diagnostics.HasError() {
		return
	}
	body = withoutKeys(body)

	existing, err := r.getSettings(ctx)
	if err == nil || client.NotFound(err) {
		resp.Diagnostics.Append(r.versionedSettings(body, true)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	if err == nil {
		body = autosenseSettingsDiff(body, existing)
	} else if !client.NotFound(err) {
		resp.Diagnostics.AddError("Error checking for existing autosense settings", err.Error())
		return
	}
	// A hashed key cannot be compared with the configured one: on create
	// every configured key is sent.
	resp.Diagnostics.Append(addKeys(ctx, body, &config, req.Plan, map[string]bool{
		fabricAttachKey.name: true,
		isisHelloKey.name:    true,
	})...)
	if resp.Diagnostics.HasError() {
		return
	}
	if len(body) == 0 {
		resp.Diagnostics.Append(r.setState(ctx, &resp.State, existing, &plan)...)
		return
	}

	if err := r.client.Do(ctx, http.MethodPatch, autosenseBasePath, body, nil); err != nil {
		resp.Diagnostics.AddError("Error creating autosense settings", err.Error())
		return
	}
	diagnostics, err = r.read(ctx, &resp.State, &plan)
	resp.Diagnostics.Append(diagnostics...)
	if err != nil {
		resp.Diagnostics.AddError("Error reading autosense settings after create", err.Error())
		return
	}
	resp.Diagnostics.Append(recordKeys(ctx, resp.Private, appliedKeys{}, resp.State, sentKeys(body))...)
}

// Read refreshes global settings and removes state when the endpoint is absent.
func (r *autosenseResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	var state autosenseResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	diagnostics, err := r.read(ctx, &resp.State, &state)
	resp.Diagnostics.Append(diagnostics...)
	if err != nil {
		if client.NotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading autosense settings", err.Error())
	}
}

// Update adopts matching singleton settings or applies the plan with PATCH.
func (r *autosenseResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state, config autosenseResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	// Only the configured settings, with their planned values: the plan also
	// holds the state values of the others (ModifyPlan), which
	// must not be sent back, and the configuration given to an apply ignores
	// lifecycle.ignore_changes, so its values must not be sent either.
	planned, diagnostics := r.requestBody(ctx, &plan)
	resp.Diagnostics.Append(diagnostics...)
	configured, diagnostics := r.requestBody(ctx, &config)
	resp.Diagnostics.Append(diagnostics...)
	if resp.Diagnostics.HasError() {
		return
	}
	planned, configured = withoutKeys(planned), withoutKeys(configured)
	var configuredOnly func(planned, configured map[string]any) map[string]any
	configuredOnly = func(planned, configured map[string]any) map[string]any {
		body := make(map[string]any)
		for name, mask := range configured {
			value, ok := planned[name]
			if !ok {
				continue
			}
			plannedObject, isObject := value.(map[string]any)
			maskObject, maskIsObject := mask.(map[string]any)
			if isObject && maskIsObject {
				if nested := configuredOnly(plannedObject, maskObject); len(nested) > 0 {
					body[name] = nested
				}
				continue
			}
			body[name] = value
		}
		return body
	}
	body := configuredOnly(planned, configured)

	existing, err := r.getSettings(ctx)
	if err == nil || client.NotFound(err) {
		resp.Diagnostics.Append(r.versionedSettings(body, true)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	if err == nil {
		body = autosenseSettingsDiff(body, existing)
	} else if !client.NotFound(err) {
		resp.Diagnostics.AddError("Error checking existing autosense settings", err.Error())
		return
	}
	// A key is sent again when its version changes, or when the switch
	// reports another hash than after the last write (changed on the switch).
	applied, diagnostics := readAppliedKeys(ctx, req.Private)
	resp.Diagnostics.Append(diagnostics...)
	send := map[string]bool{
		fabricAttachKey.name: !plan.FabricAttachAuthKeyWoVersion.Equal(state.FabricAttachAuthKeyWoVersion) ||
			keyChanged(ctx, req.State, fabricAttachKey, applied),
		isisHelloKey.name: !plan.IsisHelloAuthKeyWoVersion.Equal(state.IsisHelloAuthKeyWoVersion) ||
			keyChanged(ctx, req.State, isisHelloKey, applied),
	}
	resp.Diagnostics.Append(addKeys(ctx, body, &config, req.Plan, send)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if len(body) == 0 {
		resp.Diagnostics.Append(r.setState(ctx, &resp.State, existing, &plan)...)
		return
	}

	if err := r.client.Do(ctx, http.MethodPatch, autosenseBasePath, body, nil); err != nil {
		resp.Diagnostics.AddError("Error updating autosense settings", err.Error())
		return
	}
	diagnostics, err = r.read(ctx, &resp.State, &plan)
	resp.Diagnostics.Append(diagnostics...)
	if err != nil {
		resp.Diagnostics.AddError("Error reading autosense settings after update", err.Error())
		return
	}
	resp.Diagnostics.Append(recordKeys(ctx, resp.Private, applied, resp.State, sentKeys(body))...)
}

// Delete resets global Autosense settings to autosenseDefaults because the
// singleton endpoint does not support deletion.
func (r *autosenseResource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	defaults := apiSettings(autosenseDefaults)
	existing, err := r.getSettings(ctx)
	if err != nil {
		if client.NotFound(err) {
			return
		}
		resp.Diagnostics.AddError("Error reading autosense settings before reset", err.Error())
		return
	}
	r.versionedSettings(defaults, false)
	reset := autosenseSettingsDiff(defaults, existing)
	if isis, ok := reset["isis"].(map[string]any); ok {
		if _, hasMetric := isis["l1Metric"]; hasMetric {
			auto, hasAuto := isis["l1MetricAutoEnabled"]
			if !hasAuto {
				if existingIsis, ok := existing["isis"].(map[string]any); ok {
					auto = existingIsis["l1MetricAutoEnabled"]
				}
			}
			if auto == true {
				delete(isis, "l1Metric")
				if len(isis) == 0 {
					delete(reset, "isis")
				}
			}
		}
	}
	if len(reset) == 0 {
		return
	}

	if err := r.client.Do(
		ctx,
		http.MethodPatch,
		autosenseBasePath,
		reset,
		nil,
	); err != nil {
		resp.Diagnostics.AddError(
			"Error resetting autosense settings",
			err.Error(),
		)
	}
}

// autosenseDefault is one setting that destroy resets, with the value it is
// reset to and where that value comes from.
type autosenseDefault struct {
	attribute string // Terraform attribute path, e.g. "fabric_attach.ovs.status"
	value     any    // bool, int64 or string, as sent to the API
	source    string // "OpenAPI" or "device"
}

// Sources of the reset values. The OpenAPI default wins; where the OpenAPI has
// none, the factory value of a switch (7520-48XT-6C) read in the
// device check is used (Implementation/Device_check_results.md, run 2).
const (
	sourceOpenAPI = "OpenAPI"
	sourceDevice  = "device"
)

// autosenseDefaults is the one table of the global settings fe_autosense
// destroy resets. The authentication keys are not reset.
var autosenseDefaults = []autosenseDefault{
	{"access_diffserv_enabled", true, sourceOpenAPI},
	// The observed 7520 factory value is true; the OpenAPI default wins.
	{"auto_mlt_enabled", false, sourceOpenAPI},
	{"dhcp_detection_enabled", true, sourceOpenAPI},
	{"dot1p_override_enabled", true, sourceOpenAPI},
	{"fabric_attach.camera.dot1x_status", "AUTO", sourceOpenAPI},
	{"fabric_attach.msg_auth_enabled", true, sourceOpenAPI},
	{"fabric_attach.ovs.status", "AUTO", sourceOpenAPI},
	{"fabric_attach.proxy.auth_force_enabled", false, sourceOpenAPI},
	{"fabric_attach.wap_type1.status", "AUTO", sourceOpenAPI},
	{"voice.dot1x_lldp_auth_enabled", false, sourceOpenAPI},
	{"data_isid", int64(0), sourceDevice},
	{"onboarding_isid", int64(15999999), sourceDevice},
	{"wait_interval", int64(35), sourceDevice},
	{"dot1x_multihost.eap_mac_max", int64(4), sourceDevice},
	{"dot1x_multihost.mac_max", int64(4), sourceDevice},
	{"dot1x_multihost.non_eap_mac_max", int64(4), sourceDevice},
	{"isis.l1metric", int64(10), sourceDevice},
	{"isis.l1metric_auto_enabled", true, sourceDevice},
	{"fabric_attach.camera.isid", int64(0), sourceDevice},
	{"fabric_attach.ovs.isid", int64(0), sourceDevice},
	{"fabric_attach.wap_type1.isid", int64(0), sourceDevice},
	{"fabric_attach.proxy.mgmt_cvid", int64(0), sourceDevice},
	{"fabric_attach.proxy.mgmt_isid", int64(0), sourceDevice},
	{"fabric_attach.proxy.no_auth_isid", int64(0), sourceDevice},
	{"fabric_attach.proxy.ring_mgmt_cvid", int64(0), sourceDevice},
	{"fabric_attach.proxy.ring_mgmt_isid", int64(0), sourceDevice},
	{"voice.cvid", int64(0), sourceDevice},
	{"voice.isid", int64(0), sourceDevice},
}

// apiSettings converts a defaults table into the nested API request body.
func apiSettings(defaults []autosenseDefault) map[string]any {
	settings := map[string]any{}
	for _, d := range defaults {
		names := strings.Split(d.attribute, ".")
		object := settings
		for _, name := range names[:len(names)-1] {
			key := terraformNameToAPI(name)
			child, ok := object[key].(map[string]any)
			if !ok {
				child = map[string]any{}
				object[key] = child
			}
			object = child
		}
		object[terraformNameToAPI(names[len(names)-1])] = d.value
	}
	return settings
}
