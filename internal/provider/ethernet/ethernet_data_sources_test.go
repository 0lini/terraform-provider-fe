// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package ethernet

import (
	"context"

	"fmt"
	"net/http"
	"net/http/httptest"

	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"

	"github.com/hashicorp/terraform-plugin-framework/tfsdk"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"terraform-provider-fe/internal/provider/client"
)

func TestEthernetDataSources(t *testing.T) {
	cases := []struct {
		factory                                     func() datasource.DataSource
		name, endpoint, method, response, attribute string
		want                                        any
	}{
		{NewEthernetInterfaceDataSource, "ethernet_interface", "/v0/configuration/ports/1:3", "GET", `{"enabled":false,"autoAdvertisementsList":["1000-FULL"],"debounceTimer":0,"partition":"1X100G","vimGroupSpeedOnly":true}`, "enabled", false},
		{NewEthernetInterfacesDataSource, "ethernet_interfaces", ethernetInterfacePath, "GET", `[{"name":"1:3","settings":{"enabled":false,"autoAdvertisementsList":["1000-FULL"]}}]`, "ethernet_interfaces", nil},
		{NewEthernetPortGlobalDataSource, "ethernet_port_global", ethernetPortGlobalPath, "GET", `{"flowControlMode":false,"flowControlModeOperStatus":true,"advancedFeatureBandwidthReservation":"LOW"}`, "flow_control_mode_oper_status", true},
		{NewEthernetInterfaceStateDataSource, "ethernet_interface_state", "/v1/state/ports/1:3", "GET", `{"operState":"UP","operAutoNegotiation":false,"congPkts":0}`, "oper_auto_negotiation", false},
		{NewEthernetInterfacesStateDataSource, "ethernet_interfaces_state", "/v1/state/ports", "GET", `[{"name":"1:3","settings":{"operState":"UP","operAutoNegotiation":false,"congPkts":0}}]`, "ethernet_interfaces_state", nil},
		{NewEthernetLinkFlapDetectionDataSource, "ethernet_link_flap_detection", ethernetLinkFlapDetectionPath, "GET", `{"enabled":false,"generateTrap":true,"interval":60,"threshold":20,"portSettings":[{"port":"1:3","enabled":true}]}`, "generate_trap", true},
		{NewEthernetLinkFlapDetectionStateDataSource, "ethernet_link_flap_detection_state", "/v0/state/link-flap-detect", "GET", `[{"port":"1:3","enabled":true,"currentLinkFlaps":0,"lastLinkFlapTime":1650477173,"thresholdExceeded":2}]`, "ethernet_link_flap_detection_state", nil},
		{NewEthernetEeeStatesDataSource, "ethernet_eee_states", "/v0/state/eee/ports", "GET", `[{"name":"1:3","settings":{"eeeStatus":"ENABLED","eeeRxDuration":0,"eeeTxEventsCount":5}}]`, "ethernet_eee_states", nil},
	}
	for _, test := range cases {
		for _, version := range []string{"9.3.1", "9.4.1"} {
			t.Run(test.name+"/"+version, func(t *testing.T) {
				ctx := context.Background()
				instance := test.factory()
				var schemaResponse datasource.SchemaResponse
				instance.Schema(ctx, datasource.SchemaRequest{}, &schemaResponse)
				generatedSchema := schemaResponse.Schema
				if test.name == "ethernet_interface" {
					for _, name := range []string{"partition", "vim_group_speed_only"} {
						if _, present := generatedSchema.Attributes[name]; present {
							t.Errorf("%s must not be exposed by the data source", name)
						}
					}
				}
				if diagnostics := generatedSchema.ValidateImplementation(ctx); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
				var metadata datasource.MetadataResponse
				instance.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "fe"}, &metadata)
				if metadata.TypeName != "fe_"+test.name {
					t.Fatal(metadata.TypeName)
				}
				calls, status := 0, http.StatusOK
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					calls++
					if request.Method != test.method || request.URL.Path != test.endpoint || request.URL.RawQuery != "" {
						t.Errorf("unexpected request %s %s", request.Method, request.URL)
					}
					writer.Header().Set("Content-Type", "application/json")
					writer.WriteHeader(status)
					response := test.response
					if version == "9.4.1" && test.name == "ethernet_link_flap_detection" {
						response = `{"enabled":false,"generateTrap":true,"interval":60,"threshold":20}`
					}
					if version == "9.4.1" && test.name == "ethernet_port_global" {
						response = `{"flowControlMode":false,"flowControlModeOperStatus":true,"advancedFeatureBandwidthReservation":"LOW","advancedFeatureBandwidthReservationStatus":"HIGH","globalPortLockedForConfigChange":false}`
					}
					fmt.Fprint(writer, response)
				}))
				defer server.Close()
				var configureResponse datasource.ConfigureResponse
				configurable, ok := instance.(datasource.DataSourceWithConfigure)
				if !ok {
					t.Fatalf("%T does not implement datasource.DataSourceWithConfigure", instance)
				}
				configurable.Configure(ctx, datasource.ConfigureRequest{ProviderData: client.New(server.URL, "", "", false)}, &configureResponse)
				if configureResponse.Diagnostics.HasError() {
					t.Fatal(configureResponse.Diagnostics)
				}
				values := map[string]any{}
				if _, keyed := generatedSchema.Attributes["port"]; keyed {
					values["port"] = "1:3"
				}
				config := tfsdk.Config{Schema: generatedSchema, Raw: ethernetDataSourcesTestRaw(t, generatedSchema.Type(), values)}
				response := datasource.ReadResponse{State: tfsdk.State{Schema: generatedSchema}}
				instance.Read(ctx, datasource.ReadRequest{Config: config}, &response)
				if response.Diagnostics.HasError() {
					t.Fatal(response.Diagnostics)
				}
				if calls != 1 {
					t.Fatalf("calls = %d", calls)
				}
				var object map[string]tftypes.Value
				if err := response.State.Raw.As(&object); err != nil {
					t.Fatal(err)
				}
				if test.name == "ethernet_interface" {
					for _, name := range []string{"partition", "vim_group_speed_only"} {
						if _, present := object[name]; present {
							t.Errorf("%s must not be stored in data source state", name)
						}
					}
				}
				for key, value := range values {
					if !object[key].Equal(tftypes.NewValue(object[key].Type(), value)) {
						t.Errorf("state did not preserve %s: %s", key, object[key])
					}
				}
				if test.want != nil {
					if !object[test.attribute].Equal(tftypes.NewValue(object[test.attribute].Type(), test.want)) {
						t.Errorf("unexpected %s: %s", test.attribute, object[test.attribute])
					}
				} else {
					var elements []tftypes.Value
					if err := object[test.attribute].As(&elements); err != nil || len(elements) != 1 {
						t.Fatalf("collection = %v, error %v", elements, err)
					}
					if test.name == "ethernet_interfaces_state" {
						var element, settings map[string]tftypes.Value
						if err := elements[0].As(&element); err != nil {
							t.Fatal(err)
						}
						if err := element["settings"].As(&settings); err != nil {
							t.Fatal(err)
						}
						if !element["name"].Equal(tftypes.NewValue(tftypes.String, "1:3")) ||
							!settings["oper_auto_negotiation"].Equal(tftypes.NewValue(tftypes.Bool, false)) ||
							!settings["cong_pkts"].Equal(tftypes.NewValue(tftypes.Number, 0)) {
							t.Fatalf("unexpected interface state: %v", element)
						}
					}
				}
				status = http.StatusInternalServerError
				response.Diagnostics = nil
				instance.Read(ctx, datasource.ReadRequest{Config: config}, &response)
				if !response.Diagnostics.HasError() {
					t.Fatal("HTTP failure must report a diagnostic")
				}
			})
		}
	}
}

func TestEthernetInterfaceStateV1Response(t *testing.T) {
	const deviceResponse = `{
		"congPkts":0,"connectorType":"TRANSCEIVER","disabledReason":"NONE",
		"ifIndex":193,"localName":"1/2","macAddress":"e4:db:ae:57:78:01",
		"operAutoNegotiation":true,"operDuplex":"NONE","operSpeed":"0M","operState":"DOWN",
		"rateLimitDropCounter":0,"silkscreenName":"2","transceiverCableLength":"NOT_APPLICABLE",
		"transceiverSpeed":"25G","transceiverType":"NONE","type":"ETHERNET",
		"utilization":{"rx":{"avg":0,"max":0,"min":0},"tx":{"avg":0,"max":0,"min":0}}
	}`
	for _, test := range []struct {
		name       string
		factory    func() datasource.DataSource
		collection bool
	}{
		{"single port", NewEthernetInterfaceStateDataSource, false},
		{"all ports", NewEthernetInterfacesStateDataSource, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				calls++
				endpoint := "/v1/state/ports/1:2"
				if test.collection {
					endpoint = "/v1/state/ports"
				}
				if request.Method != http.MethodGet || request.URL.Path != endpoint {
					t.Errorf("expected GET %s, got %s %s", endpoint, request.Method, request.URL.Path)
					writer.WriteHeader(http.StatusNotFound)
					return
				}
				if test.collection {
					fmt.Fprintf(writer, `[{"name":"1:2","settings":%s}]`, deviceResponse)
					return
				}
				fmt.Fprint(writer, deviceResponse)
			}))
			defer server.Close()
			instance := test.factory()
			var configureResponse datasource.ConfigureResponse
			configurable, ok := instance.(datasource.DataSourceWithConfigure)
			if !ok {
				t.Fatalf("%T does not implement datasource.DataSourceWithConfigure", instance)
			}
			configurable.Configure(ctx, datasource.ConfigureRequest{ProviderData: client.New(server.URL, "", "", false)}, &configureResponse)
			if configureResponse.Diagnostics.HasError() {
				t.Fatal(configureResponse.Diagnostics)
			}
			var schemaResponse datasource.SchemaResponse
			instance.Schema(ctx, datasource.SchemaRequest{}, &schemaResponse)
			configValues := map[string]any{}
			if !test.collection {
				configValues["port"] = "1:2"
			}
			config := tfsdk.Config{Schema: schemaResponse.Schema, Raw: ethernetDataSourcesTestRaw(t, schemaResponse.Schema.Type(), configValues)}
			response := datasource.ReadResponse{State: tfsdk.State{Schema: schemaResponse.Schema}}
			instance.Read(ctx, datasource.ReadRequest{Config: config}, &response)
			if response.Diagnostics.HasError() || calls != 1 {
				t.Fatalf("diagnostics = %v, requests = %d", response.Diagnostics, calls)
			}
			settings := map[string]any{
				"cong_pkts": 0, "connector_type": "TRANSCEIVER", "if_index": 193,
				"local_name": "1/2", "mac_address": "e4:db:ae:57:78:01",
				"oper_auto_negotiation": true, "oper_duplex": "NONE", "oper_speed": "0M", "oper_state": "DOWN",
				"rate_limit_drop_counter": 0, "silkscreen_name": "2", "transceiver_cable_length": "NOT_APPLICABLE",
				"transceiver_speed": "25G", "transceiver_type": "NONE", "type": "ETHERNET",
				"utilization": map[string]any{
					"rx": map[string]any{"avg": 0, "max": 0, "min": 0},
					"tx": map[string]any{"avg": 0, "max": 0, "min": 0},
				},
			}
			var expected map[string]any
			if test.collection {
				expected = map[string]any{"ethernet_interfaces_state": []any{map[string]any{"name": "1:2", "settings": settings}}}
			} else {
				settings["port"] = "1:2"
				expected = settings
			}
			want := ethernetDataSourcesTestRaw(t, schemaResponse.Schema.Type(), expected)
			if !response.State.Raw.Equal(want) {
				t.Fatalf("state did not preserve the v1 response:\ngot %s\nwant %s", response.State.Raw, want)
			}
		})
	}
}

func TestEthernetDataSourcesMissingKey(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		factory func() datasource.DataSource
		key     string
	}{
		{NewEthernetInterfaceDataSource, "port"},
		{NewEthernetInterfaceStateDataSource, "port"},
	} {
		for _, value := range []any{nil, "", tftypes.UnknownValue} {
			t.Run(fmt.Sprintf("%s/%v", test.key, value), func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					t.Error("invalid port identifier must not send an HTTP request")
					writer.WriteHeader(http.StatusBadRequest)
				}))
				defer server.Close()
				instance := test.factory()
				var configureResponse datasource.ConfigureResponse
				configurable, ok := instance.(datasource.DataSourceWithConfigure)
				if !ok {
					t.Fatalf("%T does not implement datasource.DataSourceWithConfigure", instance)
				}
				configurable.Configure(ctx, datasource.ConfigureRequest{ProviderData: client.New(server.URL, "", "", false)}, &configureResponse)
				var schemaResponse datasource.SchemaResponse
				instance.Schema(ctx, datasource.SchemaRequest{}, &schemaResponse)
				values := make(map[string]tftypes.Value)
				for name, attribute := range schemaResponse.Schema.Attributes {
					values[name] = tftypes.NewValue(attribute.GetType().TerraformType(ctx), nil)
				}
				values[test.key] = tftypes.NewValue(tftypes.String, value)
				config := tfsdk.Config{Schema: schemaResponse.Schema, Raw: tftypes.NewValue(schemaResponse.Schema.Type().TerraformType(ctx), values)}
				var response datasource.ReadResponse
				instance.Read(ctx, datasource.ReadRequest{Config: config}, &response)
				if !response.Diagnostics.HasError() {
					t.Fatal("missing or unknown port identifier must report an error")
				}
			})
		}
	}
}

func TestEthernetDataSourcesConfigurationDiagnostics(t *testing.T) {
	ctx := context.Background()

	for _, factory := range []func() datasource.DataSource{NewEthernetInterfaceDataSource, NewEthernetInterfacesDataSource, NewEthernetInterfaceStateDataSource, NewEthernetInterfacesStateDataSource, NewEthernetPortGlobalDataSource, NewEthernetLinkFlapDetectionDataSource, NewEthernetLinkFlapDetectionStateDataSource, NewEthernetEeeStatesDataSource} {
		instance := factory()
		var response datasource.ReadResponse
		instance.Read(ctx, datasource.ReadRequest{}, &response)
		if !response.Diagnostics.HasError() {
			t.Fatal("unconfigured data source must report an error")
		}
		var configureResponse datasource.ConfigureResponse
		configurable, ok := instance.(datasource.DataSourceWithConfigure)
		if !ok {
			t.Fatalf("%T does not implement datasource.DataSourceWithConfigure", instance)
		}
		configurable.Configure(ctx, datasource.ConfigureRequest{ProviderData: "wrong"}, &configureResponse)
		if !configureResponse.Diagnostics.HasError() {
			t.Fatal("invalid data source provider data must be rejected")
		}
	}
}
func ethernetDataSourcesTestRaw(t *testing.T, schemaType attr.Type, values map[string]any) tftypes.Value {
	t.Helper()
	value, err := ethernetAttributeValue(context.Background(), schemaType, values)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := value.ToTerraformValue(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
