// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package misc

import (
	"context"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
)

const openapiStatePath = "/v0/state/openapi"

var _ datasource.DataSource = &openapiStateDataSource{}

func NewOpenapiStateDataSource() datasource.DataSource {
	return &openapiStateDataSource{}
}

type openapiStateDataSource struct {
	client *client.Client
}

type openapiStateModel struct {
	ApplicationVersion types.String `tfsdk:"application_version"`
	SchemaVersion      types.String `tfsdk:"schema_version"`
}

func (d *openapiStateDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_openapi_state"
}

func (d *openapiStateDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Read the Fabric Engine OpenAPI application and schema versions from the device.",
		Attributes: map[string]schema.Attribute{
			"application_version": schema.StringAttribute{
				MarkdownDescription: "The OpenAPI application version reported by the device.",
				Computed:            true,
			},
			"schema_version": schema.StringAttribute{
				MarkdownDescription: "The OpenAPI schema version reported by the device.",
				Computed:            true,
			},
		},
	}
}

func (d *openapiStateDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (d *openapiStateDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	var result struct {
		Application *string `json:"application"`
		Schema      *string `json:"schema"`
		Version     *struct {
			Application *string `json:"application"`
			Schema      *string `json:"schema"`
		} `json:"version"`
	}

	if !configure.Ready(d.client, &resp.Diagnostics) {
		return
	}

	if err := d.client.Do(ctx, http.MethodGet, openapiStatePath, nil, &result); err != nil {
		resp.Diagnostics.AddError("Error reading fe_openapi_state", err.Error())
		return
	}

	applicationVersion := result.Application
	schemaVersion := result.Schema
	if result.Version != nil {
		if applicationVersion == nil {
			applicationVersion = result.Version.Application
		}
		if schemaVersion == nil {
			schemaVersion = result.Version.Schema
		}
	}

	var state openapiStateModel
	if applicationVersion != nil {
		state.ApplicationVersion = types.StringValue(*applicationVersion)
	}
	if schemaVersion != nil {
		state.SchemaVersion = types.StringValue(*schemaVersion)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
