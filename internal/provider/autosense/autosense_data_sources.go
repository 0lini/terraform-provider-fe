// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package autosense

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
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	gen_ds_autosense "terraform-provider-fe/internal/provider/autosense/generated/datasource_autosense"
	gen_ds_autosense_port "terraform-provider-fe/internal/provider/autosense/generated/datasource_autosense_port"
	gen_ds_autosense_port_states "terraform-provider-fe/internal/provider/autosense/generated/datasource_autosense_port_states"
	gen_ds_autosense_ports "terraform-provider-fe/internal/provider/autosense/generated/datasource_autosense_ports"
	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
)

// Configuration and operational-state endpoints used by Autosense data sources.
const (
	autosensePortPath       = "/v0/configuration/autosense/port"
	autosensePath           = "/v0/configuration/autosense"
	autosensePortsPath      = "/v0/configuration/autosense/ports"
	autosensePortStatesPath = "/v0/state/autosense/ports"
)

var (
	_ datasource.DataSource = (*autosenseDataSource)(nil)
	_ datasource.DataSource = (*autosensePortDataSource)(nil)
	_ datasource.DataSource = (*autosensePortsDataSource)(nil)
	_ datasource.DataSource = (*autosensePortStatesDataSource)(nil)
)

// NewAutosenseDataSource constructs the global settings data source.
func NewAutosenseDataSource() datasource.DataSource {
	return &autosenseDataSource{}
}

// NewAutosensePortDataSource constructs the keyed port settings data source.
func NewAutosensePortDataSource() datasource.DataSource {
	return &autosensePortDataSource{}
}

// NewAutosensePortsDataSource constructs the port settings collection data source.
func NewAutosensePortsDataSource() datasource.DataSource {
	return &autosensePortsDataSource{}
}

// NewAutosensePortStatesDataSource constructs the port-state collection data source.
func NewAutosensePortStatesDataSource() datasource.DataSource {
	return &autosensePortStatesDataSource{}
}

// autosenseDataSource reads singleton global Autosense settings.
type autosenseDataSource struct {
	client *client.Client
}

// autosensePortDataSource reads settings for one port identifier.
type autosensePortDataSource struct {
	client *client.Client
}

// autosensePortsDataSource reads settings for all Autosense ports.
type autosensePortsDataSource struct {
	client *client.Client
}

// autosensePortStatesDataSource reads operational state for all Autosense ports.
type autosensePortStatesDataSource struct {
	client *client.Client
}

// Metadata sets the global data-source name to fe_autosense.
func (d *autosenseDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_autosense"
}

// Schema exposes the generated global Autosense data-source schema, with the
// key values (returned hashed) Sensitive.
func (d *autosenseDataSource) Schema(ctx context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = gen_ds_autosense.AutosenseDataSourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Reads the global auto-sense settings of a Fabric Engine switch. The authentication key values are the hashes the switch returns."
	for _, key := range autosenseKeyAttributes {
		attributes := resp.Schema.Attributes
		for _, name := range key {
			nested, ok := attributes[name].(datasourceschema.SingleNestedAttribute)
			if !ok {
				attributes = nil
				break
			}
			attributes = nested.Attributes
		}
		if value, ok := attributes["value"].(datasourceschema.StringAttribute); ok {
			value.Sensitive = true
			attributes["value"] = value
		}
	}
}

// Configure stores the shared API client for global settings reads.
func (d *autosenseDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

// Read fetches global settings, removes the embedded ports field owned by the
// collection data source, maps API names, and writes generated typed state.
func (d *autosenseDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configure.Ready(d.client, &resp.Diagnostics) {
		return
	}

	var state map[string]any
	if err := d.client.Do(ctx, http.MethodGet, autosensePath, nil, &state); err != nil {
		resp.Diagnostics.AddError("Error reading fe_autosense", err.Error())
		return
	}
	state = terraformAttributeMap(state)
	delete(state, "ports")
	autosenseSetState(ctx, &resp.State, gen_ds_autosense.AutosenseDataSourceSchema(ctx).Type(), state, &resp.Diagnostics)
}

// Metadata sets the keyed port data-source name to fe_autosense_port.
func (d *autosensePortDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_autosense_port"
}

// Schema exposes the generated keyed port data-source schema.
func (d *autosensePortDataSource) Schema(ctx context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = gen_ds_autosense_port.AutosensePortDataSourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Reads the auto-sense settings of one port."
}

// Configure stores the shared API client for keyed port reads.
func (d *autosensePortDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

// Read escapes and fetches one port identifier, preserves that identifier in
// state, maps API names, and writes generated typed values.
func (d *autosensePortDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configure.Ready(d.client, &resp.Diagnostics) {
		return
	}

	var port types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("port"), &port)...)
	if resp.Diagnostics.HasError() {
		return
	}
	requestPath := autosensePortPath + "/" + url.PathEscape(port.ValueString())

	var state map[string]any
	if err := d.client.Do(ctx, http.MethodGet, requestPath, nil, &state); err != nil {
		resp.Diagnostics.AddError("Error reading fe_autosense_port", err.Error())
		return
	}
	state = terraformAttributeMap(state)
	state["port"] = port.ValueString()
	autosenseSetState(ctx, &resp.State, gen_ds_autosense_port.AutosensePortDataSourceSchema(ctx).Type(), state, &resp.Diagnostics)
}

// Metadata sets the settings collection data-source name to fe_autosense_ports.
func (d *autosensePortsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_autosense_ports"
}

// Schema exposes the generated Autosense port collection schema.
func (d *autosensePortsDataSource) Schema(ctx context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = gen_ds_autosense_ports.AutosensePortsDataSourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Reads the auto-sense settings of every port."
}

// Configure stores the shared API client for port collection reads.
func (d *autosensePortsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

// Read fetches all configured ports and converts the API array into the
// generated nested set stored under autosense_ports.
func (d *autosensePortsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configure.Ready(d.client, &resp.Diagnostics) {
		return
	}

	var ports []any
	if err := d.client.Do(ctx, http.MethodGet, autosensePortsPath, nil, &ports); err != nil {
		resp.Diagnostics.AddError("Error reading fe_autosense_ports", err.Error())
		return
	}
	state := map[string]any{"autosense_ports": terraformAttributeNames(ports)}
	autosenseSetState(ctx, &resp.State, gen_ds_autosense_ports.AutosensePortsDataSourceSchema(ctx).Type(), state, &resp.Diagnostics)
}

// Metadata sets the state collection name to fe_autosense_port_states.
func (d *autosensePortStatesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_autosense_port_states"
}

// Schema exposes the generated Autosense port-state collection schema.
func (d *autosensePortStatesDataSource) Schema(ctx context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = gen_ds_autosense_port_states.AutosensePortStatesDataSourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Reads the auto-sense state of every port."
}

// Configure stores the shared API client for port-state collection reads.
func (d *autosensePortStatesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

// Read fetches operational state for all ports and converts the API array into
// the generated nested set stored under autosense_port_states.
func (d *autosensePortStatesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configure.Ready(d.client, &resp.Diagnostics) {
		return
	}

	var states []any
	if err := d.client.Do(ctx, http.MethodGet, autosensePortStatesPath, nil, &states); err != nil {
		resp.Diagnostics.AddError("Error reading fe_autosense_port_states", err.Error())
		return
	}
	state := map[string]any{"autosense_port_states": terraformAttributeNames(states)}
	autosenseSetState(ctx, &resp.State, gen_ds_autosense_port_states.AutosensePortStatesDataSourceSchema(ctx).Type(), state, &resp.Diagnostics)
}

// autosenseSetState converts Terraform-named values into the whole state of
// a schema type and writes it once, so a conversion error leaves the state
// unchanged. Attributes without a value are null; values the schema does not
// have are ignored.
func autosenseSetState(ctx context.Context, state *tfsdk.State, schemaType attr.Type, values map[string]any, diagnostics *diag.Diagnostics) {
	value, err := autosenseAttributeValue(ctx, schemaType, values)
	if err != nil {
		diagnostics.AddError("Error converting autosense API response", err.Error())
		return
	}
	terraformValue, err := value.ToTerraformValue(ctx)
	if err != nil {
		diagnostics.AddError("Error converting autosense API response", err.Error())
		return
	}
	state.Raw = terraformValue
}

// autosenseAttributeValue round-trips an API value through its exact Terraform
// type, including generated custom objects and nested set elements.
func autosenseAttributeValue(ctx context.Context, attributeType attr.Type, value any) (attr.Value, error) {
	terraformType := attributeType.TerraformType(ctx)
	terraformValue := tftypes.NewValue(terraformType, nil)
	if value != nil {
		rawValue, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("encode value: %w", err)
		}

		terraformValue, err = tftypes.ValueFromJSONWithOpts(rawValue, terraformType, tftypes.ValueFromJSONOpts{
			IgnoreUndefinedAttributes: true,
		})
		if err != nil {
			return nil, fmt.Errorf("decode typed value: %w", err)
		}
	}

	attributeValue, err := attributeType.ValueFromTerraform(ctx, terraformValue)
	if err != nil {
		return nil, fmt.Errorf("create framework value: %w", err)
	}
	return attributeValue, nil
}

// terraformAttributeMap converts the keys of an API object to Terraform
// attribute names. A nil input yields an empty, non-nil map.
func terraformAttributeMap(value map[string]any) map[string]any {
	mapped, ok := terraformAttributeNames(value).(map[string]any)
	if !ok {
		return map[string]any{}
	}
	return mapped
}

// terraformAttributeNames recursively maps API camelCase keys to Terraform
// names and normalizes JSON numbers before typed state conversion.
func terraformAttributeNames(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		mapped := make(map[string]any, len(typed))
		for key, child := range typed {
			name, ok := terraformAttributeNameOverrides[key]
			if !ok {
				name = camelToSnake(key)
			}
			mapped[name] = terraformAttributeNames(child)
		}
		return mapped
	case []any:
		mapped := make([]any, len(typed))
		for index, child := range typed {
			mapped[index] = terraformAttributeNames(child)
		}
		return mapped
	case json.Number:
		if integer, err := typed.Int64(); err == nil {
			return integer
		}
		if number, err := typed.Float64(); err == nil {
			return number
		}
		return typed.String()
	default:
		return value
	}
}

// terraformAttributeNameOverrides maps the API names that camelToSnake and
// terraformNameToAPI do not round-trip (the L1 acronym) to Terraform names.
// TestAutosenseAttributeNamesRoundTrip finds any new one.
var terraformAttributeNameOverrides = map[string]string{
	"l1Metric":            "l1metric",
	"l1MetricAutoEnabled": "l1metric_auto_enabled",
}

// camelToSnake converts one API camelCase name into Terraform snake_case.
func camelToSnake(value string) string {
	var result strings.Builder
	for index, character := range value {
		if unicode.IsUpper(character) {
			if index > 0 {
				result.WriteByte('_')
			}
			result.WriteRune(unicode.ToLower(character))
			continue
		}
		result.WriteRune(character)
	}
	return result.String()
}
