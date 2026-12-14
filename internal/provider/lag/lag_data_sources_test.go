// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package lag

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"terraform-provider-fe/internal/provider/client"
	gen_ds_lag "terraform-provider-fe/internal/provider/lag/generated/datasource_lag"
	gen_ds_lag_state "terraform-provider-fe/internal/provider/lag/generated/datasource_lag_state"
	gen_ds_lag_states "terraform-provider-fe/internal/provider/lag/generated/datasource_lag_states"
	gen_ds_lags "terraform-provider-fe/internal/provider/lag/generated/datasource_lags"
)

// TestLagDataSourceSchemas verifies all four generated data-source schemas and
// their framework implementations remain valid.
func TestLagDataSourceSchemas(t *testing.T) {
	ctx := context.Background()
	for name, dataSourceSchema := range map[string]datasourceSchema{
		"lag":        gen_ds_lag.LagDataSourceSchema(ctx),
		"lags":       gen_ds_lags.LagsDataSourceSchema(ctx),
		"lag_state":  gen_ds_lag_state.LagStateDataSourceSchema(ctx),
		"lag_states": gen_ds_lag_states.LagStatesDataSourceSchema(ctx),
	} {
		if diagnostics := dataSourceSchema.ValidateImplementation(ctx); diagnostics.HasError() {
			t.Fatalf("%s schema implementation validation failed: %v", name, diagnostics.Errors())
		}
	}
}

// datasourceSchema shortens the common generated schema type in table tests.
type datasourceSchema = datasourceschema.Schema

// TestLagCollectionAttributeValues verifies configuration and operational API
// arrays become non-null generated nested Terraform sets.
func TestLagCollectionAttributeValues(t *testing.T) {
	ctx := context.Background()
	lagsSchema := gen_ds_lags.LagsDataSourceSchema(ctx)
	lagsValue, err := lagAttributeValue(ctx, lagsSchema.Attributes["lags"].GetType(), []any{
		map[string]any{
			"lag_id":            "10",
			"name":              "uplink",
			"member_ports":      []any{"1:1"},
			"lacp_key":          "10",
			"load_balance_algo": "CUSTOM",
			"mode":              "LACP",
			"dynamic":           false,
			"origin":            "CONFIG",
			"flex_uni":          false,
		},
	})
	if err != nil {
		t.Fatalf("convert lags: %s", err)
	}
	if value, ok := lagsValue.(basetypes.SetValue); !ok || value.IsNull() || len(value.Elements()) != 1 {
		t.Fatalf("unexpected lags value: %#v", lagsValue)
	}

	statesSchema := gen_ds_lag_states.LagStatesDataSourceSchema(ctx)
	statesValue, err := lagAttributeValue(ctx, statesSchema.Attributes["lag_states"].GetType(), []any{
		map[string]any{"lag_id": "10", "name": "uplink", "member_ports": []any{"1:1"}},
	})
	if err != nil {
		t.Fatalf("convert lag states: %s", err)
	}
	if value, ok := statesValue.(basetypes.SetValue); !ok || value.IsNull() || len(value.Elements()) != 1 {
		t.Fatalf("unexpected lag states value: %#v", statesValue)
	}
}

// TestLagDataSourceRead verifies keyed path escaping, a request without a query,
// API-name conversion, typed state conversion, and identifier preservation.
func TestLagDataSourceRead(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.EscapedPath() != lagPath+"/lag%2F1" || req.URL.RawQuery != "" {
			t.Errorf("unexpected request: %s %s?%s", req.Method, req.URL.EscapedPath(), req.URL.RawQuery)
		}
		resp.Header().Set("Content-Type", "application/json")
		_, _ = resp.Write([]byte(`{"lagId":"lag/1","name":"uplink","memberPorts":["1:1"],"mode":"LACP","dynamic":false,"origin":"CONFIG","flexUni":false}`))
	}))
	defer server.Close()

	ctx := context.Background()
	dataSourceSchema := gen_ds_lag.LagDataSourceSchema(ctx)
	configured := gen_ds_lag.LagModel{
		Dynamic:         types.BoolNull(),
		FlexUni:         types.BoolNull(),
		Id:              types.StringValue("lag/1"),
		LacpKey:         types.StringNull(),
		LoadBalanceAlgo: types.StringNull(),
		MemberPorts:     types.ListNull(types.StringType),
		Mode:            types.StringNull(),
		Name:            types.StringNull(),
		Origin:          types.StringNull(),
	}
	var configValue basetypes.ObjectValue
	if diagnostics := tfsdk.ValueFrom(ctx, &configured, dataSourceSchema.Type(), &configValue); diagnostics.HasError() {
		t.Fatalf("initialize config: %v", diagnostics.Errors())
	}
	rawConfig, err := configValue.ToTerraformValue(ctx)
	if err != nil {
		t.Fatalf("convert config to Terraform value: %s", err)
	}
	config := tfsdk.Config{Raw: rawConfig, Schema: dataSourceSchema}

	response := datasource.ReadResponse{State: tfsdk.State{
		Raw:    tftypes.NewValue(dataSourceSchema.Type().TerraformType(ctx), nil),
		Schema: dataSourceSchema,
	}}
	(&lagDataSource{client: client.New(server.URL, "", "", false)}).Read(ctx, datasource.ReadRequest{Config: config}, &response)
	if response.Diagnostics.HasError() {
		t.Fatalf("read failed: %v", response.Diagnostics.Errors())
	}
	var state gen_ds_lag.LagModel
	if diagnostics := response.State.Get(ctx, &state); diagnostics.HasError() {
		t.Fatalf("decode state: %v", diagnostics.Errors())
	}
	if state.Id.ValueString() != "lag/1" || state.Name.ValueString() != "uplink" {
		t.Fatalf("unexpected state: %#v", state)
	}
	var ports []string
	if diagnostics := state.MemberPorts.ElementsAs(ctx, &ports, false); diagnostics.HasError() || len(ports) != 1 || ports[0] != "1:1" {
		t.Fatalf("unexpected member ports: %#v (%v)", ports, diagnostics.Errors())
	}
}
