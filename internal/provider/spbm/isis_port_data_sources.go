// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package spbm

import (
	"context"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	genIsisPort "terraform-provider-fe/internal/provider/spbm/generated/datasource_isis_port"
	genIsisPorts "terraform-provider-fe/internal/provider/spbm/generated/datasource_isis_ports"
	genIsisPortsState "terraform-provider-fe/internal/provider/spbm/generated/datasource_isis_ports_state"
)

var _ datasource.DataSourceWithConfigure = (*isisPortDataSource)(nil)

// isisPortDataSource reads a list of IS-IS ports into the attribute of the
// same name as the data source; keyed ones read the port in "port".
type isisPortDataSource struct {
	client      *client.Client
	name        string
	endpoint    string
	description string
	list        string
	keyed       bool
	schema      func(context.Context) datasourceschema.Schema
}

// NewIsisPortDataSource constructs the fe_isis_port data source.
func NewIsisPortDataSource() datasource.DataSource {
	return &isisPortDataSource{
		name: "isis_port", endpoint: isisPortsPath, keyed: true, schema: genIsisPort.IsisPortDataSourceSchema,
		description: "Reads the IS-IS settings of one port. The set is empty when IS-IS is not configured on the port.",
		list:        "The IS-IS settings of the port, one entry for each area.",
	}
}

// NewIsisPortsDataSource constructs the fe_isis_ports data source.
func NewIsisPortsDataSource() datasource.DataSource {
	return &isisPortDataSource{
		name: "isis_ports", endpoint: isisPortsPath, schema: genIsisPorts.IsisPortsDataSourceSchema,
		description: "Reads the IS-IS settings of every port IS-IS is configured on. Ports in a LAG, also one created by auto-sense, are not included.",
		list:        "The IS-IS settings, one entry for each port and area.",
	}
}

// NewIsisPortsStateDataSource constructs the fe_isis_ports_state data source.
func NewIsisPortsStateDataSource() datasource.DataSource {
	return &isisPortDataSource{
		name: "isis_ports_state", endpoint: "/v0/state/spbm/isis/ports", schema: genIsisPortsState.IsisPortsStateDataSourceSchema,
		description: "Reads the IS-IS state of every port IS-IS is configured on, for example to find fabric links without an adjacency.",
		list:        "The IS-IS state, one entry for each port and area.",
	}
}

// isisPortNames maps the attributes to the API names. The API spells
// "adjacencies" wrong in the state.
var isisPortNames = map[string]string{
	"port": "port", "area_type": "areaType", "enabled": "enabled", "l1hello_multiplier": "l1HelloMultiplier", "l1hello_timer": "l1HelloTimer",
	"l1ispriority": "l1ISPriority", "auth_key_id": "authKeyId", "auth_key_type": "authKeyType",
	"spbm": "spbm", "id": "id", "interface_type": "interfaceType",
	"l1metric": "l1Metric", "l1metric_auto": "l1MetricAuto", "l1metric_operational": "l1MetricOperational", "origin": "origin",
	"enabled_operational": "enabledOperational", "adjacencies_num": "adjancenciesNum", "adjacencies_up_num": "adjancenciesUpNum",
}

var isisPortDescriptions = map[string]string{
	"port": "The name of the port, for example `1:5`.", "area_type": "IS-IS area, `HOME` or `REMOTE`.", "enabled": "Whether IS-IS is enabled on the port.",
	"l1hello_multiplier": "Number of missed hello packets after which a neighbor is declared down.", "l1hello_timer": "Interval between hello packets in milliseconds.",
	"l1ispriority": "Priority, only used on broadcast interfaces.",
	"auth_key_id":  "Authentication key ID.", "auth_key_type": "Authentication of the hello packets: `NONE`, `SIMPLE`, `HMAC_MD5` or `HMAC_SHA_256`.",
	"spbm": "SPBM settings of the port.", "enabled_operational": "Whether IS-IS is running on the port.",
	"adjacencies_num": "Number of neighbors.", "adjacencies_up_num": "Number of neighbors that are up.",
	"spbm.enabled": "Whether SPBM is enabled on the port.", "spbm.id": "ID of the SPBM instance.", "spbm.interface_type": "Interface type.",
	"spbm.l1metric": "Configured IS-IS level 1 metric.", "spbm.l1metric_auto": "Whether the switch sets the metric from the port speed.",
	"spbm.l1metric_operational": "IS-IS level 1 metric in use.", "spbm.origin": "Where the SPBM setting comes from: `CONFIG`, `AUTO_SENSE` or `DYNAMIC`.",
}

func (d *isisPortDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + d.name
}

func (d *isisPortDataSource) Schema(ctx context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = d.schema(ctx)
	resp.Schema.MarkdownDescription = d.description
	describeIsisPort("", resp.Schema.Attributes)
	if list, ok := resp.Schema.Attributes[d.name].(datasourceschema.SetNestedAttribute); ok {
		list.MarkdownDescription = d.list
		describeIsisPort("", list.NestedObject.Attributes)
		resp.Schema.Attributes[d.name] = list
	}
}

func describeIsisPort(parent string, attributes map[string]datasourceschema.Attribute) {
	for name, attribute := range attributes {
		description := isisPortDescriptions[parent+name]
		switch typed := attribute.(type) {
		case datasourceschema.BoolAttribute:
			typed.MarkdownDescription = description
			attributes[name] = typed
		case datasourceschema.Int64Attribute:
			typed.MarkdownDescription = description
			attributes[name] = typed
		case datasourceschema.StringAttribute:
			typed.MarkdownDescription = description
			attributes[name] = typed
		case datasourceschema.SingleNestedAttribute:
			typed.MarkdownDescription = description
			describeIsisPort(name+".", typed.Attributes)
			attributes[name] = typed
		}
	}
}

func (d *isisPortDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (d *isisPortDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configure.Ready(d.client, &resp.Diagnostics) {
		return
	}
	endpoint, values := d.endpoint, map[string]any{}
	if d.keyed {
		var port types.String
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("port"), &port)...)
		if resp.Diagnostics.HasError() {
			return
		}
		endpoint = isisPortPath(port)
		values["port"] = port.ValueString()
	}
	ports := []any{}
	if err := d.client.Do(ctx, http.MethodGet, endpoint, nil, &ports); err != nil {
		resp.Diagnostics.AddError("Error reading fe_"+d.name, err.Error())
		return
	}
	values[d.name] = isisPortValues(ports)
	spbmSetState(ctx, &resp.State, values, &resp.Diagnostics)
}

func isisPortValues(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(typed))
		for name, apiName := range isisPortNames {
			if child, found := typed[apiName]; found {
				result[name] = isisPortValues(child)
			}
		}
		return result
	case []any:
		result := make([]any, len(typed))
		for index, child := range typed {
			result[index] = isisPortValues(child)
		}
		return result
	default:
		return value
	}
}
