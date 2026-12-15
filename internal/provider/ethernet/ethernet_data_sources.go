// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package ethernet

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	genEEE "terraform-provider-fe/internal/provider/ethernet/generated/datasource_ethernet_eee_states"
	genInterface "terraform-provider-fe/internal/provider/ethernet/generated/datasource_ethernet_interface"
	genInterfaceState "terraform-provider-fe/internal/provider/ethernet/generated/datasource_ethernet_interface_state"
	genInterfaces "terraform-provider-fe/internal/provider/ethernet/generated/datasource_ethernet_interfaces"
	genInterfacesState "terraform-provider-fe/internal/provider/ethernet/generated/datasource_ethernet_interfaces_state"
	genFlap "terraform-provider-fe/internal/provider/ethernet/generated/datasource_ethernet_link_flap_detection"
	genFlapState "terraform-provider-fe/internal/provider/ethernet/generated/datasource_ethernet_link_flap_detection_state"
	genGlobal "terraform-provider-fe/internal/provider/ethernet/generated/datasource_ethernet_port_global"
)

type ethernetDataSource struct {
	client                             *client.Client
	name, endpoint, method, collection string
	key                                string
	description                        string
	schema                             func(context.Context) schema.Schema
	model                              func() any
}

type ethernetInterfaceDataSource struct{ ethernetDataSource }
type ethernetInterfacesDataSource struct{ ethernetDataSource }
type ethernetInterfaceStateDataSource struct{ ethernetDataSource }
type ethernetInterfacesStateDataSource struct{ ethernetDataSource }
type ethernetPortGlobalDataSource struct{ ethernetDataSource }
type ethernetLinkFlapDetectionDataSource struct{ ethernetDataSource }
type ethernetLinkFlapDetectionStateDataSource struct{ ethernetDataSource }
type ethernetEeeStatesDataSource struct{ ethernetDataSource }

var (
	_ datasource.DataSource              = (*ethernetInterfaceDataSource)(nil)
	_ datasource.DataSource              = (*ethernetInterfacesDataSource)(nil)
	_ datasource.DataSource              = (*ethernetInterfaceStateDataSource)(nil)
	_ datasource.DataSource              = (*ethernetInterfacesStateDataSource)(nil)
	_ datasource.DataSource              = (*ethernetPortGlobalDataSource)(nil)
	_ datasource.DataSource              = (*ethernetLinkFlapDetectionDataSource)(nil)
	_ datasource.DataSource              = (*ethernetLinkFlapDetectionStateDataSource)(nil)
	_ datasource.DataSource              = (*ethernetEeeStatesDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*ethernetDataSource)(nil)
)

func NewEthernetInterfaceDataSource() datasource.DataSource {
	return &ethernetInterfaceDataSource{ethernetDataSource{
		name: "ethernet_interface", endpoint: ethernetInterfacePath, method: http.MethodGet, key: "port",
		description: "Reads the settings of one Ethernet port, identified by its port name in `port` (for example `1:2`).",
		schema: func(ctx context.Context) schema.Schema {
			result := genInterface.EthernetInterfaceDataSourceSchema(ctx)
			delete(result.Attributes, "partition")
			delete(result.Attributes, "vim_group_speed_only")
			return result
		},
		model: func() any { return &types.Object{} },
	}}
}

func NewEthernetInterfacesDataSource() datasource.DataSource {
	return &ethernetInterfacesDataSource{ethernetDataSource{
		name: "ethernet_interfaces", endpoint: ethernetInterfacePath, method: http.MethodGet, collection: "ethernet_interfaces",
		description: "Reads the settings of every Ethernet port.",
		schema:      genInterfaces.EthernetInterfacesDataSourceSchema, model: func() any { return &genInterfaces.EthernetInterfacesModel{} },
	}}
}

func NewEthernetInterfaceStateDataSource() datasource.DataSource {
	return &ethernetInterfaceStateDataSource{ethernetDataSource{
		name: "ethernet_interface_state", endpoint: "/v1/state/ports", method: http.MethodGet, key: "port",
		description: "Reads the operational state of one Ethernet port, identified by its port name in `port` (for example `1:2`).",
		schema:      genInterfaceState.EthernetInterfaceStateDataSourceSchema, model: func() any { return &genInterfaceState.EthernetInterfaceStateModel{} },
	}}
}

func NewEthernetInterfacesStateDataSource() datasource.DataSource {
	return &ethernetInterfacesStateDataSource{ethernetDataSource{
		name: "ethernet_interfaces_state", endpoint: "/v1/state/ports", method: http.MethodGet, collection: "ethernet_interfaces_state",
		description: "Reads the operational state of every Ethernet port.",
		schema:      genInterfacesState.EthernetInterfacesStateDataSourceSchema, model: func() any { return &genInterfacesState.EthernetInterfacesStateModel{} },
	}}
}

func NewEthernetPortGlobalDataSource() datasource.DataSource {
	return &ethernetPortGlobalDataSource{ethernetDataSource{
		name: "ethernet_port_global", endpoint: ethernetPortGlobalPath, method: http.MethodGet,
		description: "Reads the global Ethernet port settings.",
		schema:      genGlobal.EthernetPortGlobalDataSourceSchema, model: func() any { return &genGlobal.EthernetPortGlobalModel{} },
	}}
}

func NewEthernetLinkFlapDetectionDataSource() datasource.DataSource {
	return &ethernetLinkFlapDetectionDataSource{ethernetDataSource{
		name: "ethernet_link_flap_detection", endpoint: ethernetLinkFlapDetectionPath, method: http.MethodGet,
		description: "Reads the global link-flap detection settings.",
		schema:      genFlap.EthernetLinkFlapDetectionDataSourceSchema, model: func() any { return &genFlap.EthernetLinkFlapDetectionModel{} },
	}}
}

func NewEthernetLinkFlapDetectionStateDataSource() datasource.DataSource {
	return &ethernetLinkFlapDetectionStateDataSource{ethernetDataSource{
		name: "ethernet_link_flap_detection_state", endpoint: "/v0/state/link-flap-detect", method: http.MethodGet, collection: "ethernet_link_flap_detection_state",
		description: "Reads the link-flap detection state of every port: whether detection is enabled, and the current and last link flaps.",
		schema:      genFlapState.EthernetLinkFlapDetectionStateDataSourceSchema, model: func() any { return &genFlapState.EthernetLinkFlapDetectionStateModel{} },
	}}
}

func NewEthernetEeeStatesDataSource() datasource.DataSource {
	return &ethernetEeeStatesDataSource{ethernetDataSource{
		name: "ethernet_eee_states", endpoint: "/v0/state/eee/ports", method: http.MethodGet, collection: "ethernet_eee_states",
		description: "Reads the Energy Efficient Ethernet (EEE) state of every port.",
		schema:      genEEE.EthernetEeeStatesDataSourceSchema, model: func() any { return &genEEE.EthernetEeeStatesModel{} },
	}}
}

func (d *ethernetDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + d.name
}

func (d *ethernetDataSource) Schema(ctx context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = d.schema(ctx)
	resp.Schema.MarkdownDescription = d.description
}

func (d *ethernetDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (d *ethernetDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configure.Ready(d.client, &resp.Diagnostics) {
		return
	}
	model := d.model()
	resp.Diagnostics.Append(req.Config.Get(ctx, model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	endpoint := d.endpoint
	var port types.String
	if d.key != "" {
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(d.key), &port)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if port.IsNull() || port.IsUnknown() || port.ValueString() == "" {
			resp.Diagnostics.AddAttributeError(path.Root(d.key), "Missing port identifier", fmt.Sprintf("The %s attribute must identify an Ethernet port.", d.key))
			return
		}
		endpoint += "/" + url.PathEscape(port.ValueString())
		if d.method == http.MethodPost {
			endpoint += "/:start"
		}
	}
	values := make(map[string]any)
	if d.collection != "" {
		var response []any
		if err := d.client.Do(ctx, d.method, endpoint, nil, &response); err != nil {
			resp.Diagnostics.AddError("Error reading fe_"+d.name, err.Error())
			return
		}
		if response == nil {
			response = []any{}
		}
		values[d.collection] = ethernetTerraformNames(response)
	} else {
		var response map[string]any
		if err := d.client.Do(ctx, d.method, endpoint, nil, &response); err != nil {
			resp.Diagnostics.AddError("Error reading fe_"+d.name, err.Error())
			return
		}
		var ok bool
		values, ok = ethernetTerraformNames(response).(map[string]any)
		if !ok {
			resp.Diagnostics.AddError("Error converting Ethernet response", "Expected an object response.")
			return
		}
	}
	if d.key != "" {
		values[d.key] = port.ValueString()
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	for name, attribute := range d.schema(ctx).Attributes {
		value, err := ethernetAttributeValue(ctx, attribute.GetType(), values[name])
		if err != nil {
			resp.Diagnostics.AddError("Error converting Ethernet response", fmt.Sprintf("attribute %q: %s", name, err))
			return
		}
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(name), value)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
}

func ethernetAttributeValue(ctx context.Context, attributeType attr.Type, value any) (attr.Value, error) {
	terraformType := attributeType.TerraformType(ctx)
	terraformValue := tftypes.NewValue(terraformType, nil)
	if value != nil {
		rawValue, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		terraformValue, err = tftypes.ValueFromJSONWithOpts(rawValue, terraformType, tftypes.ValueFromJSONOpts{IgnoreUndefinedAttributes: true})
		if err != nil {
			return nil, err
		}
	}
	return attributeType.ValueFromTerraform(ctx, terraformValue)
}

func ethernetTerraformNames(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(typed))
		for name, item := range typed {
			var converted strings.Builder
			runes := []rune(name)
			for index, character := range runes {
				if unicode.IsUpper(character) && index > 0 && (unicode.IsLower(runes[index-1]) || (index+1 < len(runes) && unicode.IsLower(runes[index+1]) && unicode.IsUpper(runes[index-1]))) {
					converted.WriteByte('_')
				}
				converted.WriteRune(unicode.ToLower(character))
			}
			result[converted.String()] = ethernetTerraformNames(item)
		}
		return result
	case []any:
		result := make([]any, len(typed))
		for index, item := range typed {
			result[index] = ethernetTerraformNames(item)
		}
		return result
	default:
		return value
	}
}

func ethernetAPIValue(value attr.Value) (any, bool, diag.Diagnostics) {
	if value == nil || value.IsNull() || value.IsUnknown() {
		return nil, false, nil
	}
	switch typed := value.(type) {
	case basetypes.BoolValue:
		return typed.ValueBool(), true, nil
	case basetypes.StringValue:
		return typed.ValueString(), true, nil
	case basetypes.Int64Value:
		return typed.ValueInt64(), true, nil
	case basetypes.ListValue:
		result := make([]any, 0, len(typed.Elements()))
		var diagnostics diag.Diagnostics
		for _, element := range typed.Elements() {
			converted, present, elementDiagnostics := ethernetAPIValue(element)
			diagnostics.Append(elementDiagnostics...)
			if !present {
				diagnostics.AddError("Unknown advertisement", "Every advertisement list element must be known and non-null.")
				return nil, false, diagnostics
			}
			result = append(result, converted)
		}
		return result, true, diagnostics
	default:
		return nil, false, diag.Diagnostics{diag.NewErrorDiagnostic("Unsupported Ethernet value", fmt.Sprintf("cannot convert %T", value))}
	}
}

func ethernetRequestBody(_ context.Context, values map[string]attr.Value) (map[string]any, diag.Diagnostics) {
	body := make(map[string]any)
	var diagnostics diag.Diagnostics
	for name, value := range values {
		converted, present, valueDiagnostics := ethernetAPIValue(value)
		diagnostics.Append(valueDiagnostics...)
		if present {
			body[name] = converted
		}
	}
	return body, diagnostics
}

func ethernetDecodeModel(ctx context.Context, attributeType attr.Type, response map[string]any, model any) error {
	value, err := ethernetAttributeValue(ctx, attributeType, ethernetTerraformNames(response))
	if err != nil {
		return err
	}
	if diagnostics := tfsdk.ValueAs(ctx, value, model); diagnostics.HasError() {
		return fmt.Errorf("decode generated model: %v", diagnostics)
	}
	return nil
}
