// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package snmp

import (
	"context"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
)

var (
	_ resource.ResourceWithConfigure      = (*snmpV3Resource)(nil)
	_ resource.ResourceWithImportState    = (*snmpV3Resource)(nil)
	_ resource.ResourceWithModifyPlan     = (*snmpV3Resource)(nil)
	_ resource.ResourceWithValidateConfig = (*snmpV3Resource)(nil)
)

type snmpV3Resource struct{ client *client.Client }

// NewSnmpV3Resource constructs the fe_snmp_v3 resource.
func NewSnmpV3Resource() resource.Resource { return &snmpV3Resource{} }

type snmpV3Model struct {
	Users         types.Map `tfsdk:"users"`
	TrapReceivers types.Map `tfsdk:"trap_receivers"`
}

type userModel struct {
	GroupName      types.String `tfsdk:"group_name"`
	Authentication *secretModel `tfsdk:"authentication"`
	Encryption     *secretModel `tfsdk:"encryption"`
}

type secretModel struct {
	Method   types.String `tfsdk:"method"`
	Password types.String `tfsdk:"password"`
}

type v3TrapReceiverModel struct {
	Username      types.String `tfsdk:"username"`
	SecurityLevel types.String `tfsdk:"security_level"`
	Inform        types.Bool   `tfsdk:"inform"`
}

func (r *snmpV3Resource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_snmp_v3"
}

func (r *snmpV3Resource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	secret := func(description, methods string, values ...string) schema.SingleNestedAttribute {
		return schema.SingleNestedAttribute{
			Optional: true, MarkdownDescription: description,
			Attributes: map[string]schema.Attribute{
				"method": schema.StringAttribute{Required: true, MarkdownDescription: methods, Validators: []validator.String{stringvalidator.OneOf(values...)}},
				"password": schema.StringAttribute{
					Required: true, Sensitive: true, MarkdownDescription: "The password, 8 to 32 characters without white space and `?`.",
					// The switch also accepts 1 to 7, which RFC 3414 forbids and other SNMP software refuses.
					Validators: []validator.String{secretValidator{min: 8}},
				},
			},
		}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages SNMPv3: users and trap receivers.\n\n" + replacesAll +
			"A switch with factory settings has the user `initial` without authentication. This resource removes it.\n\n" +
			"Passwords are stored in the Terraform state. The switch only stores keys derived from them; the provider compares these " +
			"keys, so a password changed on the switch is detected.\n\n" +
			"The switch has one setting that enables SNMP for all versions: set it with `enabled` of `fe_snmp_settings`. This resource " +
			"does not change it.\n\n" +
			"**Destroy removes all users and trap receivers.** It does not disable SNMP.",
		Attributes: map[string]schema.Attribute{
			"users": schema.MapNestedAttribute{
				Required: true, MarkdownDescription: "All users, keyed by the user name (1 to 32 characters). Use `{}` for none.",
				Validators: []validator.Map{mapvalidator.KeysAre(name(32)...)},
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"group_name": schema.StringAttribute{
						Required: true, Validators: name(32),
						MarkdownDescription: "Group that defines what the user can access, for example from `fe_snmp_group`. The security level of the group must match the user.",
					},
					"authentication": secret("Authentication of the user. Without it, anyone who knows the user name has access.",
						"Authentication protocol: `SHA` or `MD5`.", "SHA", "MD5"),
					"encryption": secret("Encryption of the messages. Requires `authentication`.", "Encryption protocol: `AES_128` or `DES`.", "AES_128", "DES"),
				}},
			},
			"trap_receivers": schema.MapNestedAttribute{
				Required: true, MarkdownDescription: receiversDescription,
				Validators: []validator.Map{mapvalidator.KeysAre(receiverValidator{})},
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"username": schema.StringAttribute{Required: true, MarkdownDescription: "User from `users` the traps are sent with.", Validators: name(32)},
					"security_level": schema.StringAttribute{
						Required: true, MarkdownDescription: "Security of the traps: `NO_AUTH_NO_PRIV`, `AUTH_NO_PRIV` (authentication) or `AUTH_PRIV` (authentication and encryption).",
						Validators: []validator.String{stringvalidator.OneOf("NO_AUTH_NO_PRIV", "AUTH_NO_PRIV", "AUTH_PRIV")},
					},
					"inform": trapInform(),
				}},
			},
		},
	}
}

func (r *snmpV3Resource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (r *snmpV3Resource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config snmpV3Model
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || config.Users.IsUnknown() {
		return
	}
	for name, value := range config.Users.Elements() {
		object, ok := value.(types.Object)
		if !ok || object.IsUnknown() {
			continue
		}
		if object.Attributes()["authentication"].IsNull() && !object.Attributes()["encryption"].IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("users").AtMapKey(name).AtName("encryption"), "Encryption without authentication",
				"SNMPv3 has no encryption without authentication. Configure authentication as well.")
		}
	}
	if config.TrapReceivers.IsUnknown() {
		return
	}
	for address, value := range config.TrapReceivers.Elements() {
		object, ok := value.(types.Object)
		if !ok || object.IsUnknown() {
			continue
		}
		username, ok := object.Attributes()["username"].(types.String)
		if !ok || username.IsUnknown() {
			continue
		}
		if _, exists := config.Users.Elements()[username.ValueString()]; !exists { // the switch accepts it and sends nothing
			resp.Diagnostics.AddAttributeError(path.Root("trap_receivers").AtMapKey(address).AtName("username"), "Unknown SNMPv3 user",
				"The user "+username.ValueString()+" is not in users.")
		}
	}
}

func (r *snmpV3Resource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || !req.State.Raw.IsNull() || r.client == nil {
		return
	}
	var plan snmpV3Model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || plan.Users.IsUnknown() || plan.TrapReceivers.IsUnknown() {
		return
	}
	settings, err := readSNMP(ctx, r.client)
	if err != nil {
		resp.Diagnostics.AddError("Error reading the SNMP settings during planning", err.Error())
		return
	}
	removed := map[string][]string{}
	for _, entry := range settings.V3.Access {
		if _, keep := plan.Users.Elements()[entry.Username]; !keep {
			removed["users"] = append(removed["users"], entry.Username)
		}
	}
	for _, entry := range settings.V3.TrapReceiver {
		if _, keep := plan.TrapReceivers.Elements()[receiverKey(entry)]; !keep {
			removed["trap receivers"] = append(removed["trap receivers"], receiverKey(entry))
		}
	}
	warnRemoved(&resp.Diagnostics, "fe_snmp_v3", removed)
}

// read returns the settings with the passwords of known, the users in the
// plan or state. A password that does not belong to the key on the switch is
// left out, so that the next plan sets it.
func (r *snmpV3Resource) read(ctx context.Context, known types.Map, diagnostics *diag.Diagnostics) (model snmpV3Model, err error) {
	passwords := map[string]userModel{}
	if !known.IsNull() {
		diagnostics.Append(known.ElementsAs(ctx, &passwords, false)...)
	}
	settings, err := readSNMP(ctx, r.client)
	if err != nil {
		return model, err
	}
	users, receivers := map[string]userModel{}, map[string]v3TrapReceiverModel{}
	for _, entry := range settings.V3.Access {
		user := userModel{GroupName: types.StringValue(entry.GroupName)}
		before := passwords[entry.Username]
		engineID := entry.EngineID
		if engineID == "" {
			engineID = settings.EngineID
		}
		secret := func(method string, stored *snmpSecret, before *secretModel) *secretModel {
			result := &secretModel{Method: types.StringValue(method), Password: types.StringNull()}
			// The encryption key is derived with the authentication protocol, too.
			if before != nil && passwordMatches(entry.AuthenticationMethod, before.Password.ValueString(), engineID, stored) {
				result.Password = before.Password
			}
			return result
		}
		if entry.Type == typeAuth || entry.Type == typePriv {
			user.Authentication = secret(entry.AuthenticationMethod, entry.AuthenticationPassword, before.Authentication)
		}
		if entry.Type == typePriv {
			user.Encryption = secret(entry.EncryptionMethod, entry.EncryptionPassword, before.Encryption)
		}
		users[entry.Username] = user
	}
	for _, entry := range settings.V3.TrapReceiver {
		receivers[receiverKey(entry)] = v3TrapReceiverModel{
			Username: types.StringValue(entry.Username), SecurityLevel: types.StringValue(entry.SecurityLevel),
			Inform: types.BoolPointerValue(entry.Inform),
		}
	}
	model.Users = toMap(ctx, r, "users", users, diagnostics)
	model.TrapReceivers = toMap(ctx, r, "trap_receivers", receivers, diagnostics)
	return model, nil
}

func (r *snmpV3Resource) write(ctx context.Context, plan snmpV3Model, diagnostics *diag.Diagnostics) (snmpV3Model, error) {
	var users map[string]userModel
	var receivers map[string]v3TrapReceiverModel
	diagnostics.Append(plan.Users.ElementsAs(ctx, &users, false)...)
	diagnostics.Append(plan.TrapReceivers.ElementsAs(ctx, &receivers, false)...)
	if diagnostics.HasError() {
		return plan, nil
	}
	body := snmpV3{Access: []snmpUser{}, TrapReceiver: []snmpTrap{}}
	for name, user := range users {
		// The type is derived: the switch accepts AUTH without a password and
		// creates a user without authentication.
		entry := snmpUser{Username: name, GroupName: user.GroupName.ValueString(), Type: typeNoAuth}
		if user.Authentication != nil {
			entry.Type = typeAuth
			entry.AuthenticationMethod = user.Authentication.Method.ValueString()
			entry.AuthenticationPassword = &snmpSecret{Value: user.Authentication.Password.ValueString()}
		}
		if user.Encryption != nil {
			entry.Type = typePriv
			entry.EncryptionMethod = user.Encryption.Method.ValueString()
			entry.EncryptionPassword = &snmpSecret{Value: user.Encryption.Password.ValueString()}
		}
		body.Access = append(body.Access, entry)
	}
	for key, entry := range receivers {
		body.TrapReceiver = append(body.TrapReceiver, setReceiver(snmpTrap{
			Username: entry.Username.ValueString(), SecurityLevel: entry.SecurityLevel.ValueString(), Inform: entry.Inform.ValueBoolPointer(),
		}, key))
	}
	if err := r.put(ctx, body); err != nil {
		// Fabric Engine 9.4.0.0 removes the users before it adds the new ones.
		return plan, fmt.Errorf("%w\n\nThe switch may have no SNMPv3 users now. Correct the configuration and apply again", err)
	}
	return r.read(ctx, plan.Users, diagnostics)
}

// put replaces the users and trap receivers. It sends the value of enable the
// switch has, because the switch uses it for all SNMP versions.
func (r *snmpV3Resource) put(ctx context.Context, body snmpV3) error {
	defer lock(r.client)()
	settings, err := readSNMP(ctx, r.client)
	if err != nil {
		return err
	}
	body.Enable = settings.V3.Enable
	return r.client.Do(ctx, http.MethodPut, snmpPath+"/v3", body, nil)
}

func (r *snmpV3Resource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan snmpV3Model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	model, err := r.write(ctx, plan, &resp.Diagnostics)
	if err != nil {
		resp.Diagnostics.AddError("Error creating fe_snmp_v3", err.Error())
	}
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
	}
}

func (r *snmpV3Resource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state snmpV3Model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	model, err := r.read(ctx, state.Users, &resp.Diagnostics)
	if err != nil {
		resp.Diagnostics.AddError("Error reading fe_snmp_v3", err.Error())
	}
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
	}
}

func (r *snmpV3Resource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan snmpV3Model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	model, err := r.write(ctx, plan, &resp.Diagnostics)
	if err != nil {
		resp.Diagnostics.AddError("Error updating fe_snmp_v3", err.Error())
	}
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
	}
}

// Delete removes the users and trap receivers. SNMP stays enabled or disabled
// as it is.
func (r *snmpV3Resource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if err := r.put(ctx, snmpV3{Access: []snmpUser{}, TrapReceiver: []snmpTrap{}}); err != nil {
		resp.Diagnostics.AddError("Error deleting fe_snmp_v3", err.Error())
	}
}

func (r *snmpV3Resource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !importGlobal(req, resp, "fe_snmp_v3") {
		return
	}
	empty := snmpV3Model{
		Users:         toMap(ctx, r, "users", map[string]userModel{}, &resp.Diagnostics),
		TrapReceivers: toMap(ctx, r, "trap_receivers", map[string]v3TrapReceiverModel{}, &resp.Diagnostics),
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &empty)...)
}
