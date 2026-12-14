// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package vlan

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"terraform-provider-fe/internal/provider/client"
	gen_vlan "terraform-provider-fe/internal/provider/vlan/generated/datasource_vlan"
	gen_vlan_state "terraform-provider-fe/internal/provider/vlan/generated/datasource_vlan_state"
	gen_vlans "terraform-provider-fe/internal/provider/vlan/generated/datasource_vlans"
	gen_vlans_state "terraform-provider-fe/internal/provider/vlan/generated/datasource_vlans_state"
)

var (
	_ datasource.DataSource              = (*vlanDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*vlanDataSource)(nil)
)

type vlanDataSource struct {
	client     *client.Client
	name       string
	endpoint   string
	collection string
	keyed      bool
	schema     func(context.Context) schema.Schema
}

func NewVlanDataSource() datasource.DataSource {
	return &vlanDataSource{name: "vlan", endpoint: vlanBasePath, keyed: true, schema: gen_vlan.VlanDataSourceSchema}
}

func NewVlansDataSource() datasource.DataSource {
	return &vlanDataSource{name: "vlans", endpoint: vlanBasePath, collection: "vlans", schema: gen_vlans.VlansDataSourceSchema}
}

func NewVlanStateDataSource() datasource.DataSource {
	return &vlanDataSource{name: "vlan_state", endpoint: "/v1/state/vlan", keyed: true, schema: gen_vlan_state.VlanStateDataSourceSchema}
}

func NewVlansStateDataSource() datasource.DataSource {
	return &vlanDataSource{name: "vlans_state", endpoint: "/v1/state/vlan", collection: "vlans_state", schema: gen_vlans_state.VlansStateDataSourceSchema}
}

func (d *vlanDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + d.name
}

func (d *vlanDataSource) Schema(ctx context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = d.dataSourceSchema(ctx)
}

func (d *vlanDataSource) dataSourceSchema(ctx context.Context) schema.Schema {
	generated := d.schema(ctx)
	if d.name == "vlan" {
		generated.MarkdownDescription += " Includes the CVLAN I-SID binding discovered from the device, including bindings created outside Terraform."
		generated.Attributes["isid"] = schema.Int64Attribute{
			Computed:            true,
			MarkdownDescription: "The CVLAN I-SID identifier bound to this VLAN, or -1 when no CVLAN binding exists.",
		}
		generated.Attributes["isid_name"] = schema.StringAttribute{
			Computed:            true,
			MarkdownDescription: "The name of the CVLAN I-SID bound to this VLAN, or null when no CVLAN binding exists.",
		}
	}
	if d.name == "vlans" {
		if count, exists := generated.Attributes["count"]; exists {
			generated.Attributes["page_size"] = count
			delete(generated.Attributes, "count")
		}
	}
	return generated
}

func (d *vlanDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = vlanClient(req.ProviderData, &resp.Diagnostics)
}

func (d *vlanDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		resp.Diagnostics.AddError("Provider not configured", "The provider client was not configured.")
		return
	}
	endpoint := d.endpoint
	values := make(map[string]any)
	if d.keyed {
		var id types.Int64
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("id"), &id)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if id.IsNull() || id.IsUnknown() || id.ValueInt64() < 1 || id.ValueInt64() > 4095 {
			resp.Diagnostics.AddAttributeError(path.Root("id"), "Invalid VLAN id", "Configure a known VLAN id between 1 and 4095.")
			return
		}
		values["id"] = id.ValueInt64()
		endpoint += "/" + strconv.FormatInt(id.ValueInt64(), 10)
	}
	query := url.Values{}
	if d.name == "vlans" {
		for _, name := range []string{"start", "page_size"} {
			var value types.Int64
			resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(name), &value)...)
			if !value.IsNull() && !value.IsUnknown() {
				queryName := name
				if name == "page_size" {
					queryName = "count"
				}
				query.Set(queryName, strconv.FormatInt(value.ValueInt64(), 10))
				values[name] = value.ValueInt64()
			}
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if len(query) != 0 {
		endpoint += "?" + query.Encode()
	}
	if d.collection != "" {
		var result []any
		if err := d.client.Do(ctx, http.MethodGet, endpoint, nil, &result); err != nil {
			resp.Diagnostics.AddError("Error reading fe_"+d.name, err.Error())
			return
		}
		if result == nil {
			result = []any{}
		}
		values[d.collection] = vlanTerraformNames(result)
	} else {
		var result map[string]any
		if err := d.client.Do(ctx, http.MethodGet, endpoint, nil, &result); err != nil {
			resp.Diagnostics.AddError("Error reading fe_"+d.name, err.Error())
			return
		}
		if result == nil {
			resp.Diagnostics.AddError("Invalid VLAN response", "Expected a VLAN object, but the API returned no configuration.")
			return
		}
		converted, ok := vlanTerraformNames(result).(map[string]any)
		if !ok {
			resp.Diagnostics.AddError("Invalid VLAN response", "Expected a VLAN object after converting attribute names.")
			return
		}
		for name, value := range converted {
			if name != "id" {
				values[name] = value
			}
		}
	}
	if d.name == "vlan" {
		bindings, err := readVlanISIDs(ctx, d.client)
		if err != nil {
			resp.Diagnostics.AddError("Error reading VLAN I-SID binding", err.Error())
			return
		}
		delete(values, "isid")
		delete(values, "isid_name")
		for _, binding := range bindings.Cvlan {
			if binding.PlatformVlanId == values["id"] {
				if _, found := values["isid"]; found {
					resp.Diagnostics.AddError("Invalid VLAN I-SID binding", fmt.Sprintf("Multiple CVLAN I-SID bindings found for VLAN %v.", values["id"]))
					return
				}
				values["isid"], values["isid_name"] = binding.Isid, binding.Name
			}
		}
		if _, found := values["isid"]; !found {
			values["isid"] = int64(-1)
		}
	}
	for name, attribute := range d.dataSourceSchema(ctx).Attributes {
		value, err := vlanAttributeValue(ctx, attribute.GetType(), values[name])
		if err != nil {
			resp.Diagnostics.AddError("Error converting VLAN response", fmt.Sprintf("attribute %q: %s", name, err))
			return
		}
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(name), value)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
}

func vlanClient(providerData any, diagnostics *diag.Diagnostics) *client.Client {
	if providerData == nil {
		return nil
	}
	apiClient, ok := providerData.(*client.Client)
	if !ok {
		diagnostics.AddError("Unexpected provider data", fmt.Sprintf("got %T", providerData))
		return nil
	}
	return apiClient
}

func vlanAttributeValue(ctx context.Context, attributeType attr.Type, value any) (attr.Value, error) {
	terraformType := attributeType.TerraformType(ctx)
	terraformValue := tftypes.NewValue(terraformType, nil)
	if value != nil {
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		terraformValue, err = tftypes.ValueFromJSONWithOpts(raw, terraformType, tftypes.ValueFromJSONOpts{IgnoreUndefinedAttributes: true})
		if err != nil {
			return nil, err
		}
	}
	return attributeType.ValueFromTerraform(ctx, terraformValue)
}

func vlanTerraformNames(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(typed))
		for name, child := range typed {
			var converted strings.Builder
			for index, character := range name {
				if unicode.IsUpper(character) && index > 0 {
					converted.WriteByte('_')
				}
				converted.WriteRune(unicode.ToLower(character))
			}
			key := converted.String()
			switch name {
			case "l3Mtu":
				key = "l3mtu"
			}
			result[key] = vlanTerraformNames(child)
		}
		return result
	case []any:
		result := make([]any, len(typed))
		for index, child := range typed {
			result[index] = vlanTerraformNames(child)
		}
		return result
	default:
		return value
	}
}
