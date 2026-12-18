// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package macsec

import (
	"context"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	gen "terraform-provider-fe/internal/provider/macsec/generated/resource_macsec_connectivity_association"
)

var (
	_ resource.ResourceWithConfigure   = (*macsecConnectivityAssociationResource)(nil)
	_ resource.ResourceWithImportState = (*macsecConnectivityAssociationResource)(nil)
)

type macsecConnectivityAssociationResource struct{ client *client.Client }

// NewMacsecConnectivityAssociationResource constructs the fe_macsec_connectivity_association resource.
func NewMacsecConnectivityAssociationResource() resource.Resource {
	return &macsecConnectivityAssociationResource{}
}

// associationKey is the key of the create request. The key the device
// returns is never decoded: see read.
type associationKey struct {
	Value     string  `json:"value"`
	Parity    *string `json:"parity,omitempty"`
	Encrypted *bool   `json:"encrypted,omitempty"`
}

type associationCreate struct {
	Name string         `json:"name"`
	Key  associationKey `json:"key"`
}

func (r *macsecConnectivityAssociationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_macsec_connectivity_association"
}

func (r *macsecConnectivityAssociationResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = gen.MacsecConnectivityAssociationResourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Manages a MACsec connectivity association: a name and the pre-shared key that the " +
		"ports assigned to it (`fe_macsec_port`) use.\n\n" +
		"The switch has no request that changes a connectivity association, so **every change replaces it**: it is " +
		"deleted and created again. It is assumed that the switch does not delete a connectivity association while a port " +
		"uses it. Set `connectivity_association` of `fe_macsec_port` from this resource's `name`, so that Terraform " +
		"releases the ports first.\n\n" +
		"The provider keeps the configured `key` in the state and never reads it from the switch, so a key changed on " +
		"the switch is not detected. An import therefore leaves `key` empty and the next apply replaces the connectivity " +
		"association, unless the resource has `lifecycle { ignore_changes = [key] }`.\n\n" +
		licenseNote + " " + untestedNote

	// The schema of the create request allows a name of 1 to 32 characters;
	// the device refuses fewer than 5 (measured: 422 "MACsec
	// connectivity-association name must be at least 5 characters").
	resp.Schema.Attributes["name"] = resourceschema.StringAttribute{
		Required: true,
		MarkdownDescription: "The name of the connectivity association, 5 to 32 characters. Changing it replaces the " +
			"connectivity association.",
		Validators:    []validator.String{stringvalidator.LengthBetween(5, 32)},
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
	if ports, ok := resp.Schema.Attributes["ports"].(resourceschema.ListAttribute); ok {
		ports.MarkdownDescription = "The ports that use the connectivity association, as the switch reports them."
		resp.Schema.Attributes["ports"] = ports
	}
	// TestMacsecConnectivityAssociationResourceSchema fails if the generated
	// key is not a nested attribute with these three attributes.
	key, ok := resp.Schema.Attributes["key"].(resourceschema.SingleNestedAttribute)
	if !ok {
		return
	}
	key.MarkdownDescription = "The pre-shared key (connectivity association key). Changing any part of it replaces the " +
		"connectivity association. Kept in the state as configured: whether and how the switch returns a key is not known."
	// The replacement is forced by each attribute of the key, not by the key:
	// the generated KeyType cannot convert a null object, which the framework
	// asks for after a plan modifier of the object itself, and the key is
	// null after an import with ignore_changes.
	if value, ok := key.Attributes["value"].(resourceschema.StringAttribute); ok {
		value.Sensitive = true
		value.MarkdownDescription = "The key. It is assumed to be a string of hexadecimal digits; the API definition only " +
			"says string. The format and length the switch accepts were not verified, so the provider only requires a " +
			"value that is not empty; the switch may refuse it. The provider removes the key from the error messages " +
			"and debug logs of this resource's requests, in case the switch quotes it."
		value.Validators = []validator.String{stringvalidator.LengthAtLeast(1)}
		value.PlanModifiers = append(value.PlanModifiers, stringplanmodifier.RequiresReplace())
		key.Attributes["value"] = value
	}
	// parity and encrypted are generated as optional and computed. They are
	// not computed here: it is not known whether the device returns them, and
	// a value read back that differs from the configured one would replace
	// the association on every apply.
	if parity, ok := key.Attributes["parity"].(resourceschema.StringAttribute); ok {
		parity.Computed = false
		parity.MarkdownDescription = "The transmit key parity: `ODD`, `EVEN` or `NONE`. Left out, the switch decides. " +
			"The effect of each value was not verified."
		parity.PlanModifiers = append(parity.PlanModifiers, stringplanmodifier.RequiresReplace())
		key.Attributes["parity"] = parity
	}
	if encrypted, ok := key.Attributes["encrypted"].(resourceschema.BoolAttribute); ok {
		encrypted.Computed = false
		encrypted.MarkdownDescription = "Whether `value` is given in the switch's encrypted form instead of clear " +
			"text. Left out, the switch decides. Whether the switch accepts an encrypted key was not verified."
		encrypted.PlanModifiers = append(encrypted.PlanModifiers, boolplanmodifier.RequiresReplace())
		key.Attributes["encrypted"] = encrypted
	}
	resp.Schema.Attributes["key"] = key
}

func (r *macsecConnectivityAssociationResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

// withKey returns a context whose requests never show the key in an error or
// in the debug log: a device may quote the key it refuses in its message
// (not known whether it does).
func withKey(ctx context.Context, model gen.MacsecConnectivityAssociationModel) context.Context {
	return client.WithSecrets(ctx, model.Key.Value.ValueString())
}

// read refreshes the ports of model. The name is the identity and the key is
// kept as configured: it is not known whether the device returns the key in
// clear text, masked or hashed, or the parity and the encrypted flag at all,
// so nothing of the returned key is used.
func (r *macsecConnectivityAssociationResource) read(ctx context.Context, model *gen.MacsecConnectivityAssociationModel) error {
	var current struct {
		Ports []string `json:"ports"`
	}
	if err := r.client.Do(ctx, http.MethodGet, associationPath(model.Name), nil, &current); err != nil {
		return err
	}
	model.Ports = portList(current.Ports)
	return nil
}

func (r *macsecConnectivityAssociationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data gen.MacsecConnectivityAssociationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	ctx = withKey(ctx, data)
	body := associationCreate{Name: data.Name.ValueString(), Key: associationKey{
		Value: data.Key.Value.ValueString(), Parity: knownString(data.Key.Parity), Encrypted: knownBool(data.Key.Encrypted),
	}}
	if err := r.client.Do(ctx, http.MethodPost, associationsPath, body, nil); err != nil {
		resp.Diagnostics.AddError("Error creating fe_macsec_connectivity_association", err.Error())
		return
	}
	// The association exists from here on: store it even if reading it
	// fails. That is possible here, unlike for an MKA profile, because the
	// only attribute the read fills is ports, which can be stored as empty; a
	// warning is enough, and the next refresh reads the ports.
	data.Ports = portList(nil)
	if err := r.read(ctx, &data); err != nil {
		resp.Diagnostics.AddWarning("Error reading fe_macsec_connectivity_association after creating it", err.Error())
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *macsecConnectivityAssociationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data gen.MacsecConnectivityAssociationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	ctx = withKey(ctx, data)
	if err := r.read(ctx, &data); err != nil {
		if client.NotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading fe_macsec_connectivity_association", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// Update is never reached with a change to send: every configurable
// attribute forces a replacement (the device answers 405 to PATCH and PUT,
// measured). It only stores the plan.
func (r *macsecConnectivityAssociationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data gen.MacsecConnectivityAssociationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	ctx = withKey(ctx, data)
	if err := r.read(ctx, &data); err != nil {
		resp.Diagnostics.AddError("Error reading fe_macsec_connectivity_association", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *macsecConnectivityAssociationResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data gen.MacsecConnectivityAssociationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	ctx = withKey(ctx, data)
	if err := r.client.Do(ctx, http.MethodDelete, associationPath(data.Name), nil, nil); err != nil && !client.NotFound(err) {
		resp.Diagnostics.AddError("Error deleting fe_macsec_connectivity_association", err.Error())
	}
}

func (r *macsecConnectivityAssociationResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if length := len(req.ID); length < 5 || length > 32 {
		resp.Diagnostics.AddError("Invalid MACsec connectivity association import ID",
			"The import ID must be the name of the connectivity association, 5 to 32 characters. "+
				"Example: terraform import fe_macsec_connectivity_association.uplink uplink-ca")
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("name"), req, resp)
}
