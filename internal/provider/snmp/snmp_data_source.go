// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package snmp

import (
	"cmp"
	"context"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
)

var _ datasource.DataSourceWithConfigure = (*snmpDataSource)(nil)

type snmpDataSource struct{ client *client.Client }

// NewSnmpDataSource constructs the fe_snmp data source.
func NewSnmpDataSource() datasource.DataSource { return &snmpDataSource{} }

type snmpDataModel struct {
	Name          types.String         `tfsdk:"name"`
	Contact       types.String         `tfsdk:"contact"`
	Location      types.String         `tfsdk:"location"`
	EngineID      types.String         `tfsdk:"engine_id"`
	V1V2Enabled   types.Bool           `tfsdk:"v1v2_enabled"`
	V3Enabled     types.Bool           `tfsdk:"v3_enabled"`
	Communities   []communityDataModel `tfsdk:"communities"`
	Users         []userDataModel      `tfsdk:"users"`
	Groups        []groupDataModel     `tfsdk:"groups"`
	Views         []viewDataModel      `tfsdk:"views"`
	TrapReceivers []trapDataModel      `tfsdk:"trap_receivers"`
}

type communityDataModel struct {
	Index        types.String `tfsdk:"index"`
	GroupName    types.String `tfsdk:"group_name"`
	SecurityName types.String `tfsdk:"security_name"`
	VrName       types.String `tfsdk:"vr_name"`
}

type userDataModel struct {
	Username             types.String `tfsdk:"username"`
	Type                 types.String `tfsdk:"type"`
	GroupName            types.String `tfsdk:"group_name"`
	AuthenticationMethod types.String `tfsdk:"authentication_method"`
	EncryptionMethod     types.String `tfsdk:"encryption_method"`
}

type groupDataModel struct {
	Name          types.String `tfsdk:"name"`
	VrName        types.String `tfsdk:"vr_name"`
	Model         types.String `tfsdk:"model"`
	SecurityLevel types.String `tfsdk:"security_level"`
	SecurityName  types.String `tfsdk:"security_name"`
	ReadView      types.String `tfsdk:"read_view"`
	WriteView     types.String `tfsdk:"write_view"`
	NotifyView    types.String `tfsdk:"notify_view"`
}

type viewDataModel struct {
	Name types.String   `tfsdk:"name"`
	OIDs []types.String `tfsdk:"oids"`
}

type trapDataModel struct {
	IPAddress     types.String `tfsdk:"ip_address"`
	Port          types.Int64  `tfsdk:"port"`
	Version       types.String `tfsdk:"version"`
	SecurityName  types.String `tfsdk:"security_name"`
	SecurityLevel types.String `tfsdk:"security_level"`
	Inform        types.Bool   `tfsdk:"inform"`
}

func (d *snmpDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_snmp"
}

func (d *snmpDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	text := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, MarkdownDescription: description}
	}
	list := func(description string, attributes map[string]schema.Attribute) schema.ListNestedAttribute {
		return schema.ListNestedAttribute{Computed: true, MarkdownDescription: description, NestedObject: schema.NestedAttributeObject{Attributes: attributes}}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads the SNMP configuration of the switch. Communities, passwords and keys are left out, so the result can be used in outputs.",
		Attributes: map[string]schema.Attribute{
			"name": text("System name (`sysName`)."), "contact": text("Contact (`sysContact`)."), "location": text("Location (`sysLocation`)."),
			"engine_id":    text("SNMPv3 engine ID of the switch."),
			"v1v2_enabled": schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether SNMPv1 and SNMPv2c are enabled."},
			"v3_enabled":   schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether SNMPv3 is enabled."},
			"communities": list("SNMPv1/v2c communities, without the community strings and without the entries the switch adds for its management VRFs.", map[string]schema.Attribute{
				"index": text("Index of the community."), "group_name": text("SNMP group."), "security_name": text("Security name."), "vr_name": text("VRF."),
			}),
			"users": list("SNMPv3 users.", map[string]schema.Attribute{
				"username": text("User name."), "type": text("`NO_AUTH`, `AUTH` or `PRIV`."), "group_name": text("SNMP group."),
				"authentication_method": text("Authentication protocol, empty without authentication."), "encryption_method": text("Encryption protocol, empty without encryption."),
			}),
			"groups": list("SNMP groups, one entry for each VRF, security model and level.", map[string]schema.Attribute{
				"name": text("Name of the group."), "vr_name": text("VRF."), "model": text("Security model: `1` (v1), `2` (v2c) or `3` (v3)."),
				"security_level": text("Security level."), "security_name": text("Security name."),
				"read_view": text("View for reading."), "write_view": text("View for writing."), "notify_view": text("View for notifications."),
			}),
			"views": list("Views.", map[string]schema.Attribute{
				"name": text("Name of the view."),
				"oids": schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Subtrees, with `+` if included and `-` if excluded."},
			}),
			"trap_receivers": list("Trap receivers of all versions.", map[string]schema.Attribute{
				"ip_address": text("IP address."), "port": schema.Int64Attribute{Computed: true, MarkdownDescription: "UDP port."},
				"version": text("SNMP version: `v1`, `v2c` or `v3`."), "security_name": text("Security name of a community (`v1` and `v2c`) or user (`v3`)."),
				"security_level": text("Security level of `v3`, otherwise empty."),
				"inform":         schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether informs are sent instead of traps."},
			}),
		},
	}
}

func (d *snmpDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (d *snmpDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configure.Ready(d.client, &resp.Diagnostics) {
		return
	}
	settings, err := readSNMP(ctx, d.client)
	if err != nil {
		resp.Diagnostics.AddError("Error reading fe_snmp", err.Error())
		return
	}
	text := types.StringValue
	model := snmpDataModel{
		Name: types.StringPointerValue(settings.Name), Contact: types.StringPointerValue(settings.Contact), Location: types.StringPointerValue(settings.Location),
		EngineID: text(settings.EngineID), V1V2Enabled: types.BoolValue(settings.V1V2.Enable), V3Enabled: types.BoolValue(settings.V3.Enable),
		Communities: []communityDataModel{}, Users: []userDataModel{}, Groups: []groupDataModel{}, Views: []viewDataModel{}, TrapReceivers: []trapDataModel{},
	}
	for _, entry := range settings.V1V2.Access {
		model.Communities = append(model.Communities, communityDataModel{text(entry.Index), text(entry.GroupName), text(entry.SecurityName), text(entry.VrName)})
	}
	for _, entry := range settings.V3.Access {
		model.Users = append(model.Users, userDataModel{text(entry.Username), text(entry.Type), text(entry.GroupName), text(entry.AuthenticationMethod), text(entry.EncryptionMethod)})
	}
	for _, entry := range settings.Groups {
		model.Groups = append(model.Groups, groupDataModel{
			text(entry.GroupName), text(entry.VrName), text(entry.Model), text(entry.SecurityLevel), text(entry.SecurityName),
			text(entry.ReadViewName), text(entry.WriteViewName), text(entry.NotifyViewName),
		})
	}
	for _, entry := range settings.Views {
		view := viewDataModel{Name: text(entry.ViewName), OIDs: []types.String{}}
		for _, oid := range entry.OIDs {
			view.OIDs = append(view.OIDs, text(oid))
		}
		model.Views = append(model.Views, view)
	}
	receiver := func(entry snmpTrap, version, name string) trapDataModel {
		return trapDataModel{text(entry.IPAddress.Address), types.Int64Value(entry.Port), text(version), text(name), text(entry.SecurityLevel), types.BoolPointerValue(entry.Inform)}
	}
	for _, entry := range settings.V1V2.TrapReceiver {
		model.TrapReceivers = append(model.TrapReceivers, receiver(entry, entry.Version, entry.Name))
	}
	for _, entry := range settings.V3.TrapReceiver {
		model.TrapReceivers = append(model.TrapReceivers, receiver(entry, "v3", entry.Username))
	}
	// The switch returns the entries in a different order each time.
	slices.SortFunc(model.Communities, func(a, b communityDataModel) int { return cmp.Compare(a.Index.ValueString(), b.Index.ValueString()) })
	slices.SortFunc(model.Users, func(a, b userDataModel) int { return cmp.Compare(a.Username.ValueString(), b.Username.ValueString()) })
	slices.SortFunc(model.Views, func(a, b viewDataModel) int { return cmp.Compare(a.Name.ValueString(), b.Name.ValueString()) })
	slices.SortFunc(model.Groups, func(a, b groupDataModel) int {
		key := func(g groupDataModel) []string {
			return []string{g.Name.ValueString(), g.VrName.ValueString(), g.Model.ValueString(), g.SecurityLevel.ValueString(), g.SecurityName.ValueString()}
		}
		return slices.Compare(key(a), key(b))
	})
	slices.SortFunc(model.TrapReceivers, func(a, b trapDataModel) int {
		return cmp.Or(cmp.Compare(a.IPAddress.ValueString(), b.IPAddress.ValueString()), cmp.Compare(a.Port.ValueInt64(), b.Port.ValueInt64()))
	})
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}
