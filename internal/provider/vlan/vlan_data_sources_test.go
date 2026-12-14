// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package vlan

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"terraform-provider-fe/internal/provider/client"
)

func TestVlanDataSourcesSchemas(t *testing.T) {
	ctx := context.Background()
	for _, factory := range []func() datasource.DataSource{NewVlanDataSource, NewVlansDataSource, NewVlanStateDataSource, NewVlansStateDataSource} {
		var response datasource.SchemaResponse
		factory().Schema(ctx, datasource.SchemaRequest{}, &response)
		if diagnostics := response.Schema.ValidateImplementation(ctx); diagnostics.HasError() {
			t.Fatal(diagnostics)
		}
		var metadata datasource.MetadataResponse
		factory().Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "fe"}, &metadata)
		for _, name := range []string{"isid", "isid_name"} {
			attribute, exists := response.Schema.Attributes[name]
			if metadata.TypeName == "fe_vlan" {
				if !exists || !attribute.IsComputed() || attribute.IsOptional() || attribute.IsRequired() {
					t.Fatalf("fe_vlan.%s must be computed-only", name)
				}
			} else if exists {
				t.Fatalf("unexpected attribute %s on %s", name, metadata.TypeName)
			}
		}
		for _, name := range []string{"debug", "debug_lvl"} {
			if _, present := response.Schema.Attributes[name]; present {
				t.Fatalf("unexpected data-source attribute %s", name)
			}
		}
	}
}

func TestVlanDataSourcesRead(t *testing.T) {
	for _, test := range []struct {
		name, endpoint, query, response, attribute string
		factory                                    func() datasource.DataSource
		config                                     map[string]any
	}{
		{"vlan", "/v0/configuration/vlan/100", "", `{"name":"users","vrName":"GlobalRouter","l3Mtu":1500,"mvpnIsid":{"isid":500,"macOffset":2},"addressList":[{"address":{"ipAddressType":"IPv4","address":"192.0.2.1","maskLength":24},"dynamic":false}],"taggedInterfaces":[{"interfaceType":"PORT","interfaceName":"1/1"}]}`, "name", NewVlanDataSource, map[string]any{"id": 100}},
		{"vlans", "/v0/configuration/vlan", "count=2&start=0", `[{"id":100,"name":"users","l3Mtu":1500}]`, "vlans", NewVlansDataSource, map[string]any{"start": 0, "page_size": 2}},
		{"vlan_state", "/v1/state/vlan/100", "", `{"name":"users","state":"ACTIVE","memberInterfaces":[{"interfaceType":"PORT","interfaceName":"1/1"}]}`, "name", NewVlanStateDataSource, map[string]any{"id": 100}},
		{"vlans_state", "/v1/state/vlan", "", `[{"vlanId":100,"name":"users","state":"ACTIVE"}]`, "vlans_state", NewVlansStateDataSource, map[string]any{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				if test.name == "vlan" && request.Method == http.MethodGet && request.URL.Path == vlanISIDBasePath && request.URL.RawQuery == "" {
					_, _ = response.Write([]byte(`{"cvlan":[],"suni":[],"tuni":[]}`))
					return
				}
				if request.Method != http.MethodGet || request.URL.Path != test.endpoint || request.URL.RawQuery != test.query {
					t.Errorf("unexpected request: %s %s", request.Method, request.URL)
				}
				response.Header().Set("Content-Type", "application/json")
				_, _ = response.Write([]byte(test.response))
			}))
			defer server.Close()
			ctx := context.Background()
			dataSource, ok := test.factory().(*vlanDataSource)
			if !ok {
				t.Fatal("factory did not return a *vlanDataSource")
			}
			dataSource.client = client.New(server.URL, "", "", false)
			schema := dataSource.dataSourceSchema(ctx)
			response := datasource.ReadResponse{State: tfsdk.State{Schema: schema, Raw: tftypes.NewValue(schema.Type().TerraformType(ctx), nil)}}
			dataSource.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: schema, Raw: vlanTestRaw(t, schema.Type(), test.config)}}, &response)
			if response.Diagnostics.HasError() {
				t.Fatal(response.Diagnostics)
			}
			var value attr.Value
			if diagnostics := response.State.GetAttribute(ctx, path.Root(test.attribute), &value); diagnostics.HasError() || value.IsNull() || value.IsUnknown() {
				t.Fatalf("unexpected result %v: %v", value, diagnostics)
			}
			if dataSource.keyed {
				var id types.Int64
				if diagnostics := response.State.GetAttribute(ctx, path.Root("id"), &id); diagnostics.HasError() || id.ValueInt64() != 100 {
					t.Fatalf("key not preserved: %v %v", id, diagnostics)
				}
			}
			if test.name == "vlan" {
				var mtu types.Int64
				if diagnostics := response.State.GetAttribute(ctx, path.Root("l3mtu"), &mtu); diagnostics.HasError() || mtu.ValueInt64() != 1500 {
					t.Fatalf("MTU name conversion failed: %v %v", mtu, diagnostics)
				}
			}
		})
	}
}

func TestVlanDataSourceISIDRead(t *testing.T) {
	for _, test := range []struct {
		name       string
		response   string
		status     int
		wantISID   int64
		wantName   string
		wantError  bool
		vlanFailed bool
	}{
		{name: "matching CVLAN", status: 200, response: `{"cvlan":[{"isid":100,"name":"other","platformVlanId":101},{"isid":400400,"name":"ISID-400400","platformVlanId":100}],"suni":[],"tuni":[]}`, wantISID: 400400, wantName: "ISID-400400"},
		{name: "empty name", status: 200, response: `{"cvlan":[{"isid":100,"name":"","platformVlanId":100}]}`, wantISID: 100},
		{name: "reserved ID observed", status: 200, response: `{"cvlan":[{"isid":16777215,"name":"external","platformVlanId":100}]}`, wantISID: 16777215, wantName: "external"},
		{name: "no bindings", status: 200, response: `{"cvlan":[],"suni":[],"tuni":[]}`, wantISID: -1},
		{name: "other VLAN only", status: 200, response: `{"cvlan":[{"isid":100,"name":"other","platformVlanId":101}]}`, wantISID: -1},
		{name: "non CVLAN bindings ignored", status: 200, response: `{"cvlan":[],"suni":[{"isid":100,"name":"suni","platformVlanId":100}],"tuni":[{"isid":200,"name":"tuni","platformVlanId":100}]}`, wantISID: -1},
		{name: "duplicate CVLAN binding", status: 200, response: `{"cvlan":[{"isid":100,"name":"one","platformVlanId":100},{"isid":200,"name":"two","platformVlanId":100}]}`, wantError: true},
		{name: "missing CVLAN array", status: 200, response: `{}`, wantError: true},
		{name: "malformed JSON", status: 200, response: `not JSON`, wantError: true},
		{name: "forbidden lookup", status: 403, response: `{}`, wantError: true},
		{name: "missing endpoint", status: 404, response: `{}`, wantError: true},
		{name: "VLAN read fails before lookup", vlanFailed: true, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				requests = append(requests, request.Method+" "+request.URL.RequestURI())
				switch request.URL.Path {
				case vlanBasePath + "/100":
					if test.vlanFailed {
						writer.WriteHeader(http.StatusForbidden)
						return
					}
					_, _ = writer.Write([]byte(`{"id":100,"name":"users","vrName":"GlobalRouter"}`))
				case vlanISIDBasePath:
					writer.WriteHeader(test.status)
					_, _ = writer.Write([]byte(test.response))
				default:
					t.Errorf("unexpected request: %s %s", request.Method, request.URL)
					writer.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			ctx := context.Background()
			instance, ok := NewVlanDataSource().(*vlanDataSource)
			if !ok {
				t.Fatal("factory did not return a *vlanDataSource")
			}
			instance.client = client.New(server.URL, "", "", false)
			resourceSchema := instance.dataSourceSchema(ctx)
			config := tfsdk.Config{Schema: resourceSchema, Raw: vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100})}
			prior := vlanTestRaw(t, resourceSchema.Type(), map[string]any{"id": 100, "isid": 999, "isid_name": "stale"})
			response := datasource.ReadResponse{State: tfsdk.State{Schema: resourceSchema, Raw: prior}}
			instance.Read(ctx, datasource.ReadRequest{Config: config}, &response)
			if response.Diagnostics.HasError() != test.wantError {
				t.Fatalf("unexpected diagnostics: %v", response.Diagnostics)
			}
			wantRequests := []string{"GET " + vlanBasePath + "/100"}
			if !test.vlanFailed {
				wantRequests = append(wantRequests, "GET "+vlanISIDBasePath)
			}
			if !reflect.DeepEqual(requests, wantRequests) {
				t.Fatalf("requests: %v, want %v", requests, wantRequests)
			}
			if test.wantError {
				if !response.State.Raw.Equal(prior) {
					t.Fatal("failed lookup overwrote prior state")
				}
				return
			}
			var isid types.Int64
			var name types.String
			if diagnostics := response.State.GetAttribute(ctx, path.Root("isid"), &isid); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if diagnostics := response.State.GetAttribute(ctx, path.Root("isid_name"), &name); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if test.wantISID == -1 {
				if !isid.Equal(types.Int64Value(-1)) || !name.IsNull() {
					t.Fatalf("unbound VLAN must have isid -1 and null isid_name: %s %s", isid, name)
				}
			} else if !isid.Equal(types.Int64Value(test.wantISID)) || !name.Equal(types.StringValue(test.wantName)) {
				t.Fatalf("binding: %s %s; want %d %q", isid, name, test.wantISID, test.wantName)
			}
		})
	}
}
