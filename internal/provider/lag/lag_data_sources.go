// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package lag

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
	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	gen_ds_lag "terraform-provider-fe/internal/provider/lag/generated/datasource_lag"
	gen_ds_lag_state "terraform-provider-fe/internal/provider/lag/generated/datasource_lag_state"
	gen_ds_lag_states "terraform-provider-fe/internal/provider/lag/generated/datasource_lag_states"
	gen_ds_lags "terraform-provider-fe/internal/provider/lag/generated/datasource_lags"
)

// Configuration and operational-state endpoints used by the four data sources.
const (
	lagsPath      = "/v0/configuration/lag"
	lagPath       = "/v0/configuration/lag"
	lagStatePath  = "/v0/state/lag"
	lagStatesPath = "/v0/state/lag"
)

var (
	_ datasource.DataSource = (*lagDataSource)(nil)
	_ datasource.DataSource = (*lagsDataSource)(nil)
	_ datasource.DataSource = (*lagStateDataSource)(nil)
	_ datasource.DataSource = (*lagStatesDataSource)(nil)
)

// NewLagDataSource constructs the keyed LAG configuration data source.
func NewLagDataSource() datasource.DataSource {
	return &lagDataSource{}
}

// NewLagsDataSource constructs the LAG configuration collection data source.
func NewLagsDataSource() datasource.DataSource {
	return &lagsDataSource{}
}

// NewLagStateDataSource constructs the keyed operational-state data source.
func NewLagStateDataSource() datasource.DataSource {
	return &lagStateDataSource{}
}

// NewLagStatesDataSource constructs the operational-state collection data source.
func NewLagStatesDataSource() datasource.DataSource {
	return &lagStatesDataSource{}
}

// lagDataSource reads configuration for one LAG identifier.
type lagDataSource struct {
	client *client.Client
}

// lagsDataSource reads configuration for all LAGs.
type lagsDataSource struct {
	client *client.Client
}

// lagStateDataSource reads operational state for one LAG identifier.
type lagStateDataSource struct {
	client *client.Client
}

// lagStatesDataSource reads operational state for all LAGs.
type lagStatesDataSource struct {
	client *client.Client
}

// Metadata sets the keyed configuration data-source name to fe_lag.
func (d *lagDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_lag"
}

// Schema exposes the generated keyed LAG configuration schema.
func (d *lagDataSource) Schema(ctx context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = gen_ds_lag.LagDataSourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Reads the configuration of one LAG (an MLT on Fabric Engine), identified by `id`."
}

// Configure stores the shared API client for keyed configuration reads.
func (d *lagDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

// Read fetches one escaped LAG identifier, maps API names to Terraform names,
// preserves query controls, and writes typed configuration state.
func (d *lagDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configure.Ready(d.client, &resp.Diagnostics) {
		return
	}

	id, ok := lagDataSourceID(ctx, req, &resp.Diagnostics)
	if !ok {
		return
	}
	requestPath := lagPath + "/" + url.PathEscape(id)

	var response map[string]any
	if err := d.client.Do(ctx, http.MethodGet, requestPath, nil, &response); err != nil {
		resp.Diagnostics.AddError("Error reading fe_lag", err.Error())
		return
	}
	state := lagAttributeMap(response)
	state["id"] = id
	lagSetState(ctx, &resp.State, gen_ds_lag.LagDataSourceSchema(ctx), state, &resp.Diagnostics)
}

// Metadata sets the configuration collection data-source name to fe_lags.
func (d *lagsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_lags"
}

// Schema exposes the generated LAG configuration collection schema.
func (d *lagsDataSource) Schema(ctx context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = gen_ds_lags.LagsDataSourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Reads the configuration of every LAG."
}

// Configure stores the shared API client for configuration collection reads.
func (d *lagsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

// Read fetches all LAG configurations and converts the API array into the
// generated nested set stored under the lags attribute.
func (d *lagsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configure.Ready(d.client, &resp.Diagnostics) {
		return
	}

	var response []any
	if err := d.client.Do(ctx, http.MethodGet, lagsPath, nil, &response); err != nil {
		resp.Diagnostics.AddError("Error reading fe_lags", err.Error())
		return
	}
	state := map[string]any{"lags": lagTerraformAttributeNames(response)}
	lagSetState(ctx, &resp.State, gen_ds_lags.LagsDataSourceSchema(ctx), state, &resp.Diagnostics)
}

// Metadata sets the keyed operational data-source name to fe_lag_state.
func (d *lagStateDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_lag_state"
}

// Schema exposes the generated keyed LAG operational-state schema.
func (d *lagStateDataSource) Schema(ctx context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = gen_ds_lag_state.LagStateDataSourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Reads the operational state of one LAG, identified by `id`: its name and the ports aggregated in it."
}

// Configure stores the shared API client for keyed operational-state reads.
func (d *lagStateDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

// Read fetches operational state for one escaped LAG identifier and writes it
// using the generated keyed-state attribute types.
func (d *lagStateDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configure.Ready(d.client, &resp.Diagnostics) {
		return
	}

	id, ok := lagDataSourceID(ctx, req, &resp.Diagnostics)
	if !ok {
		return
	}
	requestPath := lagStatePath + "/" + url.PathEscape(id)
	var response map[string]any
	if err := d.client.Do(ctx, http.MethodGet, requestPath, nil, &response); err != nil {
		resp.Diagnostics.AddError("Error reading fe_lag_state", err.Error())
		return
	}
	state := lagAttributeMap(response)
	state["id"] = id
	lagSetState(ctx, &resp.State, gen_ds_lag_state.LagStateDataSourceSchema(ctx), state, &resp.Diagnostics)
}

// Metadata sets the operational collection data-source name to fe_lag_states.
func (d *lagStatesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_lag_states"
}

// Schema exposes the generated LAG operational-state collection schema.
func (d *lagStatesDataSource) Schema(ctx context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = gen_ds_lag_states.LagStatesDataSourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Reads the operational state of every LAG."
}

// Configure stores the shared API client for operational collection reads.
func (d *lagStatesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

// Read fetches all LAG operational states and converts the API array into the
// generated nested set stored under the lag_states attribute.
func (d *lagStatesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configure.Ready(d.client, &resp.Diagnostics) {
		return
	}

	var response []any
	if err := d.client.Do(ctx, http.MethodGet, lagStatesPath, nil, &response); err != nil {
		resp.Diagnostics.AddError("Error reading fe_lag_states", err.Error())
		return
	}
	state := map[string]any{"lag_states": lagTerraformAttributeNames(response)}
	lagSetState(ctx, &resp.State, gen_ds_lag_states.LagStatesDataSourceSchema(ctx), state, &resp.Diagnostics)
}

// lagSetState converts and writes every generated schema attribute so custom
// nested types are preserved instead of flattened into generic values.
func lagSetState(ctx context.Context, state *tfsdk.State, dataSourceSchema datasourceschema.Schema, values map[string]any, diagnostics *diag.Diagnostics) {
	for name, attribute := range dataSourceSchema.Attributes {
		attributeValue, err := lagAttributeValue(ctx, attribute.GetType(), values[name])
		if err != nil {
			diagnostics.AddError("Error converting LAG API response", fmt.Sprintf("attribute %q: %s", name, err))
			return
		}
		diagnostics.Append(state.SetAttribute(ctx, path.Root(name), attributeValue)...)
		if diagnostics.HasError() {
			return
		}
	}
}

// lagAttributeValue round-trips an API value through its exact Terraform type,
// including generated custom object types used by nested collection elements.
func lagAttributeValue(ctx context.Context, attributeType attr.Type, value any) (attr.Value, error) {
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

// lagDataSourceID reads and validates the required identifier for keyed reads.
func lagDataSourceID(ctx context.Context, req datasource.ReadRequest, diagnostics *diag.Diagnostics) (string, bool) {
	var id types.String
	diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("id"), &id)...)
	if diagnostics.HasError() || id.IsNull() || id.IsUnknown() || id.ValueString() == "" {
		if !diagnostics.HasError() {
			diagnostics.AddError("Missing LAG id", "The id attribute must be configured.")
		}
		return "", false
	}
	return id.ValueString(), true
}

// lagAttributeMap converts an API object to Terraform attribute names. A value
// that is not an object yields an empty, non-nil map instead of a panic.
func lagAttributeMap(value any) map[string]any {
	mapped, ok := lagTerraformAttributeNames(value).(map[string]any)
	if !ok {
		return map[string]any{}
	}
	return mapped
}

// lagTerraformAttributeNames recursively converts API camelCase object keys to
// Terraform snake_case names and normalizes decoded JSON numbers.
func lagTerraformAttributeNames(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		mapped := make(map[string]any, len(typed))
		for key, child := range typed {
			mapped[lagCamelToSnake(key)] = lagTerraformAttributeNames(child)
		}
		return mapped
	case []any:
		mapped := make([]any, len(typed))
		for index, child := range typed {
			mapped[index] = lagTerraformAttributeNames(child)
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

// lagCamelToSnake converts one API camelCase name into Terraform snake_case.
func lagCamelToSnake(value string) string {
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
