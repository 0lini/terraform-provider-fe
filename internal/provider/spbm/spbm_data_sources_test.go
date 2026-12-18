// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package spbm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"terraform-provider-fe/internal/provider/client"
	genDataSource "terraform-provider-fe/internal/provider/spbm/generated/datasource_spbm_global_settings"
)

func TestSpbmGlobalSettingsDataSourceSchema(t *testing.T) {
	ctx := context.Background()
	var response datasource.SchemaResponse
	NewSpbmGlobalsettingsDataSource().Schema(ctx, datasource.SchemaRequest{}, &response)
	schema := response.Schema
	if diagnostics := schema.ValidateImplementation(ctx); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	if len(schema.Attributes) != 4 {
		t.Fatal("expected exactly the four SPBM settings, without id or debug attributes")
	}
	for name, attribute := range schema.Attributes {
		if !attribute.IsComputed() || attribute.IsOptional() || attribute.IsRequired() {
			t.Errorf("data source %s must be computed only", name)
		}
		switch attribute.(type) {
		case datasourceschema.BoolAttribute, datasourceschema.StringAttribute:
		default:
			t.Fatalf("unexpected data source attribute %s: %T", name, attribute)
		}
	}
	var metadata datasource.MetadataResponse
	NewSpbmGlobalsettingsDataSource().Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "fe"}, &metadata)
	if metadata.TypeName != "fe_spbm_global_settings" {
		t.Fatalf("incorrect metadata: %s", metadata.TypeName)
	}
}

func TestSpbmGlobalSettingsDataSourceRead(t *testing.T) {
	for _, version := range []string{"0.1.12.1", "0.1.14.7"} {
		t.Run(version, func(t *testing.T) {
			ctx := context.Background()
			current := map[string]any{
				"enabled": true, "nicknameServerEnabled": true, "nicknameServerPrefix": "B.00.00", "spbmConfigMode": false,
			}
			var methods []string
			apiClient := spbmTestClient(t, version, func(response http.ResponseWriter, request *http.Request) {
				methods = append(methods, request.Method)
				if err := json.NewEncoder(response).Encode(current); err != nil {
					t.Error(err)
				}
			})
			dataSource := &spbmGlobalsettingsDataSource{client: apiClient}
			response := datasource.ReadResponse{State: tfsdk.State{Schema: genDataSource.SpbmGlobalSettingsDataSourceSchema(ctx)}}
			dataSource.Read(ctx, datasource.ReadRequest{}, &response)
			if response.Diagnostics.HasError() {
				t.Fatal(response.Diagnostics)
			}
			if !reflect.DeepEqual(methods, []string{http.MethodGet}) {
				t.Fatalf("read methods = %v, want GET only", methods)
			}
			var model spbmGlobalsettingsDataSourceModel
			if diagnostics := response.State.Get(ctx, &model); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			want := spbmGlobalsettingsDataSourceModel{
				Enabled: types.BoolValue(true), NicknameServerEnabled: types.BoolValue(true),
				NicknameServerPrefix: types.StringValue("B.00.00"), SpbmConfigMode: types.BoolValue(false),
			}
			if !reflect.DeepEqual(model, want) {
				t.Fatalf("data source state = %#v, want %#v", model, want)
			}
		})
	}
}

func TestSpbmGlobalSettingsDataSourceMissingAndSparseResponses(t *testing.T) {
	ctx := context.Background()
	for _, status := range []int{http.StatusOK, http.StatusNotFound, http.StatusForbidden} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			apiClient := spbmTestClient(t, "0.1.12.1", func(response http.ResponseWriter, _ *http.Request) {
				response.WriteHeader(status)
				if status == http.StatusOK {
					fmt.Fprint(response, `{"enabled":false}`)
				}
			})
			response := datasource.ReadResponse{State: tfsdk.State{Schema: genDataSource.SpbmGlobalSettingsDataSourceSchema(ctx)}}
			(&spbmGlobalsettingsDataSource{client: apiClient}).Read(ctx, datasource.ReadRequest{}, &response)
			if response.Diagnostics.HasError() != (status != http.StatusOK) {
				t.Fatal(response.Diagnostics)
			}
		})
	}
}

func TestSpbmGlobalSettingsDataSourceConfiguration(t *testing.T) {
	ctx := context.Background()
	dataSource := &spbmGlobalsettingsDataSource{}
	var configured datasource.ConfigureResponse
	dataSource.Configure(ctx, datasource.ConfigureRequest{ProviderData: "invalid"}, &configured)
	if !configured.Diagnostics.HasError() {
		t.Fatal("wrong data source client type must be diagnosed")
	}
	var read datasource.ReadResponse
	dataSource.Read(ctx, datasource.ReadRequest{}, &read)
	if !read.Diagnostics.HasError() {
		t.Fatal("unconfigured data source must be diagnosed")
	}
}

func spbmAreaTestClient(t *testing.T, handler http.HandlerFunc) *client.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		if request.URL.Path == "/v0/state/openapi" {
			fmt.Fprint(response, `{"application":"0.1.14.7"}`)
			return
		}
		if request.URL.Path == "/v0/state/system" {
			fmt.Fprint(response, `{"sysName":"7520-48YE-8CE-FabricEngine"}`)
			return
		}
		handler(response, request)
	}))
	t.Cleanup(server.Close)
	return client.NewWithConfig(client.Config{Host: server.URL, Token: "test-token", Retries: 0})
}

func TestSpbmAreaDataSources(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name, endpoint, attribute, body string
		factory                         func() datasource.DataSource
	}{
		{"instance", isisPath + "/7", "spbm_instance", `[{"areaType":"HOME","id":7,"ipv6ShortcutEnabled":true,"vlans":[100,200]},{"areaType":"REMOTE","id":7,"nodeNickname":"1.00.07"}]`, NewSpbmInstanceDataSource},
		{"global", isisPath, "isis_global_settings", `[{"areaType":"HOME","sysAdminState":"ON","areaVNodeSysId":"0011.2233.4455","spbm":{"id":7,"ipv6ShortcutEnabled":true,"vlans":[100,200]}},{"areaType":"REMOTE","sysAdminState":"OFF"}]`, NewIsisGlobalSettingsDataSource},
	} {
		for _, status := range []int{http.StatusOK, http.StatusNotFound, http.StatusForbidden} {
			t.Run(test.name+"/"+fmt.Sprint(status), func(t *testing.T) {
				requests := 0
				apiClient := spbmAreaTestClient(t, func(response http.ResponseWriter, request *http.Request) {
					requests++
					if request.Method == http.MethodGet && request.URL.Path == mlagPeersPath && test.name == "global" {
						fmt.Fprint(response, `[]`)
						return
					}
					if request.Method != http.MethodGet || request.URL.Path != test.endpoint {
						t.Errorf("unexpected request: %s %s", request.Method, request.URL)
					}
					response.WriteHeader(status)
					if status == http.StatusOK {
						fmt.Fprint(response, test.body)
					}
				})
				d := test.factory()
				var schemaResponse datasource.SchemaResponse
				d.Schema(ctx, datasource.SchemaRequest{}, &schemaResponse)
				if diagnostics := schemaResponse.Schema.ValidateImplementation(ctx); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
				var metadata datasource.MetadataResponse
				d.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "fe"}, &metadata)
				if metadata.TypeName != "fe_"+test.attribute {
					t.Fatal(metadata.TypeName)
				}
				config := tfsdk.State{Schema: schemaResponse.Schema}
				var diagnostics diag.Diagnostics
				spbmSetState(ctx, &config, map[string]any{"spbm_id": 7}, &diagnostics)
				if diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
				configured, ok := d.(datasource.DataSourceWithConfigure)
				if !ok {
					t.Fatal("data source must support Configure")
				}
				var configureResponse datasource.ConfigureResponse
				configured.Configure(ctx, datasource.ConfigureRequest{ProviderData: apiClient}, &configureResponse)
				response := datasource.ReadResponse{State: tfsdk.State{Schema: schemaResponse.Schema}}
				d.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config(config)}, &response)
				wantRequests := 1
				if test.name == "global" && status == http.StatusOK {
					wantRequests = 2
				}
				if response.Diagnostics.HasError() != (status != http.StatusOK) || requests != wantRequests {
					t.Fatalf("requests=%d diagnostics=%v", requests, response.Diagnostics)
				}
				if status != http.StatusOK {
					return
				}
				var set types.Set
				if diagnostics := response.State.GetAttribute(ctx, path.Root(test.attribute), &set); diagnostics.HasError() || len(set.Elements()) != 2 {
					t.Fatalf("state=%v diagnostics=%v", set, diagnostics)
				}
				var apiValues []any
				if err := json.Unmarshal([]byte(test.body), &apiValues); err != nil {
					t.Fatal(err)
				}
				want := tfsdk.State{Schema: schemaResponse.Schema}
				spbmSetState(ctx, &want, map[string]any{"spbm_id": 7, test.attribute: spbmTerraformValues(apiValues)}, &diagnostics)
				if diagnostics.HasError() || !response.State.Raw.Equal(want.Raw) {
					t.Fatalf("unexpected state: %s; diagnostics=%v", response.State.Raw, diagnostics)
				}
			})
		}
	}
}

func TestSpbmAreaDataSourceEmptyAndMalformed(t *testing.T) {
	ctx := context.Background()
	for _, body := range []string{`[]`, `[{"sysAdminState":"ON"}]`, `{}`, `[null]`, `[{"sysAdminState":{}}]`} {
		t.Run(body, func(t *testing.T) {
			apiClient := spbmAreaTestClient(t, func(response http.ResponseWriter, request *http.Request) {
				if request.URL.Path == mlagPeersPath {
					fmt.Fprint(response, `[]`)
					return
				}
				fmt.Fprint(response, body)
			})
			d := &isisGlobalSettingsDataSource{client: apiClient}
			var schemaResponse datasource.SchemaResponse
			d.Schema(ctx, datasource.SchemaRequest{}, &schemaResponse)
			response := datasource.ReadResponse{State: tfsdk.State{Schema: schemaResponse.Schema}}
			d.Read(ctx, datasource.ReadRequest{}, &response)
			wantError := body != `[]` && body != `[{"sysAdminState":"ON"}]`
			if response.Diagnostics.HasError() != wantError {
				t.Fatal(response.Diagnostics)
			}
		})
	}
}

func TestIsisDataSourcePeerRead(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name, body string
		status     int
		wantError  bool
		wantNull   bool
	}{
		{name: "Default IPv4", status: http.StatusOK, body: `[{"peerId":"Other","peerSysId":"ffff.ffff.ffff"},{"peerId":"Default","peerSysId":"0011.2233.4466","vistVlanId":4000,"virtualBmac":"02:00:00:00:00:01","peerIpAddress":{"ipAddressType":"IPv4","address":"10.0.0.2"}}]`},
		{name: "absent", status: http.StatusOK, body: `[]`, wantNull: true},
		{name: "other peer ignored", status: http.StatusOK, body: `[{"peerId":"Other"}]`, wantNull: true},
		{name: "malformed peer", status: http.StatusOK, body: `[null]`, wantError: true},
		{name: "malformed fields", status: http.StatusOK, body: `[{"peerId":"Default","peerSysId":{}}]`, wantError: true},
		{name: "duplicate Default", status: http.StatusOK, body: `[{"peerId":"Default"},{"peerId":"Default"}]`, wantError: true},
		{name: "forbidden", status: http.StatusForbidden, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			apiClient := spbmAreaTestClient(t, func(response http.ResponseWriter, request *http.Request) {
				requests++
				if request.Method != http.MethodGet {
					t.Errorf("unexpected method %s", request.Method)
				}
				switch request.URL.Path {
				case isisPath:
					fmt.Fprint(response, `[{"areaType":"HOME","sysAdminState":"ON"}]`)
				case mlagPeersPath:
					response.WriteHeader(test.status)
					fmt.Fprint(response, test.body)
				default:
					t.Errorf("unexpected path %s", request.URL.Path)
				}
			})
			d := &isisGlobalSettingsDataSource{client: apiClient}
			var schemaResponse datasource.SchemaResponse
			d.Schema(ctx, datasource.SchemaRequest{}, &schemaResponse)
			response := datasource.ReadResponse{State: tfsdk.State{Schema: schemaResponse.Schema}}
			d.Read(ctx, datasource.ReadRequest{}, &response)
			if response.Diagnostics.HasError() != test.wantError || requests != 2 {
				t.Fatalf("requests=%d diagnostics=%v", requests, response.Diagnostics)
			}
			if test.wantError {
				return
			}
			var systemID types.String
			var address types.Object
			var vlan types.Int64
			if diagnostics := response.State.GetAttribute(ctx, path.Root("vist_vlan_id"), &vlan); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if diagnostics := response.State.GetAttribute(ctx, path.Root("peer_sys_id"), &systemID); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if diagnostics := response.State.GetAttribute(ctx, path.Root("peer_ip_address"), &address); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if test.wantNull {
				if !systemID.IsNull() || !address.IsNull() || !vlan.IsNull() {
					t.Fatalf("expected absent peer values, got %v %v", systemID, address)
				}
			} else if systemID.ValueString() != "0011.2233.4466" || address.Attributes()["address"] != types.StringValue("10.0.0.2") || vlan.ValueInt64() != 4000 {
				t.Fatalf("unexpected discovered peer values: %v %v", systemID, address)
			}
			// The settings that the switch does not report have their empty values.
			var bmac, lacp types.String
			response.State.GetAttribute(ctx, path.Root("virtual_bmac"), &bmac)
			response.State.GetAttribute(ctx, path.Root("lacp_smlt_sys_id"), &lacp)
			if test.wantNull != bmac.IsNull() || test.wantNull != lacp.IsNull() || (!test.wantNull && (bmac.ValueString() != "02:00:00:00:00:01" || lacp.ValueString() != noMAC)) {
				t.Fatalf("unexpected virtual_bmac %v and lacp_smlt_sys_id %v", bmac, lacp)
			}
		})
	}
}
