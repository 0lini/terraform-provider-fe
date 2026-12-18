// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package spbm_test

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	acctest "terraform-provider-fe/internal/acceptance_tests"
)

func TestAccSpbmIsisAreas(t *testing.T) {
	var mutex sync.Mutex
	settings := map[string]map[string]any{
		"HOME":   {"areaType": "HOME", "sysAdminState": "OFF", "sysId": "0011.2233.4455"},
		"REMOTE": {"areaType": "REMOTE", "sysAdminState": "OFF"},
	}
	instances := map[string]map[string]any{}
	peer := map[string]any{"peerId": "Default"}
	posts, deletes, vlanReads := 0, 0, 0
	blockVlanRemoval := false
	const root = "/rest/openapi/v0/configuration/spbm/isis"
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mutex.Lock()
		defer mutex.Unlock()
		writer.Header().Set("Content-Type", "application/json")
		if request.Method == http.MethodGet && request.URL.Path == "/rest/openapi/v0/state/openapi" {
			fmt.Fprint(writer, `{"application":"0.1.14.7"}`)
			return
		}
		if request.Method == http.MethodGet && request.URL.Path == "/rest/openapi/v0/state/system" {
			fmt.Fprint(writer, `{"sysName":"7520-48YE-8CE-FabricEngine"}`)
			return
		}
		if request.Method == http.MethodGet && request.URL.Path == "/rest/openapi/v0/configuration/spbm" {
			fmt.Fprint(writer, `{"spbmConfigMode":true}`)
			return
		}
		if request.Method == http.MethodGet && request.URL.Path == "/rest/openapi/v0/configuration/vlan" {
			if blockVlanRemoval {
				fmt.Fprint(writer, `[{"id":100},{"id":200}]`)
			} else {
				fmt.Fprint(writer, `[]`)
			}
			return
		}
		// The vIST VLAN is read by the apply, before IS-IS is disabled.
		if request.Method == http.MethodGet && request.URL.Path == "/rest/openapi/v0/configuration/vlan/4000" {
			vlanReads++
			fmt.Fprint(writer, `{"addressList":[{"address":{"ipAddressType":"IPv4","address":"192.0.2.1","maskLength":24}}],"taggedInterfaces":[],"untaggedInterfaces":[]}`)
			return
		}
		if request.Method == http.MethodGet && request.URL.Path == "/rest/openapi/v0/configuration/spbm/l2/isid" {
			fmt.Fprint(writer, `{"cvlan":[{"isid":104000,"platformVlanId":4000}],"tuni":[{"isid":104000,"portMembers":[]}]}`)
			return
		}
		if request.Method == http.MethodGet && request.URL.Path == "/rest/openapi/v0/configuration/mlag/peers" {
			if err := json.NewEncoder(writer).Encode([]any{peer}); err != nil {
				t.Error(err)
			}
			return
		}
		if request.Method == http.MethodGet && (request.URL.Path == root || request.URL.Path == root+"/7") {
			if request.URL.Path == root+"/7" && instances["HOME"] == nil {
				writer.WriteHeader(http.StatusNotFound)
				return
			}
			areas := []any{}
			for _, area := range []string{"HOME", "REMOTE"} {
				if request.URL.Path == root {
					current := make(map[string]any)
					for name, value := range settings[area] {
						current[name] = value
					}
					if instance, found := instances[area]; found {
						current["spbm"] = instance
					}
					areas = append(areas, current)
				} else if instance, found := instances[area]; found {
					areas = append(areas, instance)
				}
			}
			if err := json.NewEncoder(writer).Encode(areas); err != nil {
				t.Error(err)
			}
			return
		}
		if request.Method == http.MethodDelete && request.URL.Path == root+"/7/areas/HOME" {
			deletes++
			clear(instances)
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		if request.Method == http.MethodPost && request.URL.Path == root+"/areas/HOME" {
			if instances["HOME"] != nil {
				writer.WriteHeader(http.StatusConflict)
				return
			}
			var body map[string]any
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				t.Error(err)
				writer.WriteHeader(http.StatusBadRequest)
				return
			}
			if body["id"] != float64(7) || body["areaType"] != "HOME" {
				t.Errorf("invalid create body: %v", body)
			}
			posts++
			current := map[string]any{"areaType": "HOME", "id": float64(7), "origin": "CONFIG", "ipShortcutEnabled": false,
				"ipv6ShortcutEnabled": false, "lsdbTrapEnabled": false, "multicastEnabled": false,
				"multicastFwdCacheTimeout": float64(210), "stpMultihoming": false, "primaryVlan": float64(0)}
			for name, value := range body {
				current[name] = value
			}
			instances["HOME"] = current
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		if request.Method == http.MethodPut && request.URL.Path == root+"/7/areas/HOME/vlans" {
			var body map[string]any
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				t.Error(err)
				writer.WriteHeader(http.StatusBadRequest)
				return
			}
			if len(body) != 2 || body["vlans"] == nil || body["primaryVlan"] == nil || instances["HOME"] == nil {
				t.Errorf("invalid VLAN PUT: %v", body)
				writer.WriteHeader(http.StatusBadRequest)
				return
			}
			for name, value := range body {
				instances["HOME"][name] = value
			}
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		if request.Method == http.MethodPatch {
			var body map[string]any
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				t.Error(err)
				writer.WriteHeader(http.StatusBadRequest)
				return
			}
			if request.URL.Path == "/rest/openapi/v0/configuration/mlag/peers/Default" {
				if body["vistVlanId"] == float64(0) {
					address, _ := body["peerIpAddress"].(map[string]any)
					if len(body) != 5 || len(address) != 2 || address["ipAddressType"] != "IPv4" || address["address"] != "0.0.0.0" || body["peerSysId"] != "0000.0000.0000" ||
						body["virtualBmac"] != "00:00:00:00:00:00" || body["lacpSmltSysId"] != "00:00:00:00:00:00" {
						t.Errorf("invalid reset: body=%v", body)
						writer.WriteHeader(http.StatusUnprocessableEntity)
						return
					}
				} else if peer["vistVlanId"] != float64(0) {
					writer.WriteHeader(http.StatusUnprocessableEntity)
					fmt.Fprint(writer, `{"message":"Virtual IST already exists"}`)
					return
				} else if len(body) != 3 || body["peerSysId"] != "0011.2233.4455" || body["peerIpAddress"] == nil || body["vistVlanId"] != float64(4000) {
					t.Errorf("invalid peer PATCH: %v", body)
				}
				if settings["HOME"]["sysAdminState"] != "OFF" || settings["REMOTE"]["sysAdminState"] != "OFF" {
					t.Errorf("the vIST changes while IS-IS is enabled: %v", settings)
				}
				for name, value := range body {
					peer[name] = value
				}
				writer.WriteHeader(http.StatusNoContent)
				return
			}
			area, ok := body["areaType"].(string)
			if !ok || (area != "HOME" && area != "REMOTE") {
				t.Errorf("invalid patch area: %v", body)
				writer.WriteHeader(http.StatusBadRequest)
				return
			}
			var current map[string]any
			switch request.URL.Path {
			case root + "/areas/" + area:
				current = settings[area]
				// Fabric Engine 9.4.0.0 (sysid_probe.py in the lab tests).
				if id, found := body["sysId"]; found && id != current["sysId"] && (settings["HOME"]["sysAdminState"] == "ON" || settings["REMOTE"]["sysAdminState"] == "ON") {
					writer.WriteHeader(http.StatusUnprocessableEntity)
					fmt.Fprint(writer, `{"errorCode":422,"errorMessage":"ISIS - IS-IS is enabled, runtime change not allowed."}`)
					return
				}
			case root + "/7/areas/" + area:
				if instances["HOME"] == nil {
					writer.WriteHeader(http.StatusNotFound)
					return
				}
				current = instances[area]
				if current == nil {
					current = map[string]any{"id": float64(7), "areaType": area}
					instances[area] = current
				}
				for _, name := range []string{"vlans", "primaryVlan", "origin", "id", "spbmId"} {
					if _, found := body[name]; found {
						t.Errorf("unsupported instance PATCH field %s", name)
					}
				}
			default:
				t.Errorf("unexpected PATCH path %s", request.URL.Path)
				writer.WriteHeader(http.StatusNotFound)
				return
			}
			for name, value := range body {
				current[name] = value
			}
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
		writer.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	peerSettings := `
	 vist_vlan_id = 4000
	peer_sys_id = "0011.2233.4455"
	peer_ip_address = {
		ip_address_type = "IPv4"
		address = "192.0.2.2"
	}
`
	config := func(admin string, multicast bool, vlan int, nickname string) string {
		return fmt.Sprintf(`
provider "fe" {
  host = %q
  token = "test-token"
  ca_cert = %q
  retries = 0
}
resource "fe_isis_global_settings" "home" {
  area_type = "HOME"
  sys_admin_state = %q
%s
}
resource "fe_isis_global_settings" "remote" {
  area_type = "REMOTE"
  sys_admin_state = %q
	peer_sys_id = fe_isis_global_settings.home.peer_sys_id
	peer_ip_address = fe_isis_global_settings.home.peer_ip_address
	 vist_vlan_id = fe_isis_global_settings.home.vist_vlan_id
}
resource "fe_spbm_instance" "home" {
  id = 7
  area_type = "HOME"
  vlans = [%d, %d]
  primary_vlan = %d
  multicast_enabled = %t
}
resource "fe_spbm_instance" "remote" {
  id = fe_spbm_instance.home.id
  area_type = "REMOTE"
  node_nickname = %q
  lifecycle {
		replace_triggered_by = [
			fe_spbm_instance.home.id,
			fe_spbm_instance.home.area_type,
		]
  }
}
data "fe_spbm_instance" "this" {
  spbm_id = fe_spbm_instance.home.id
  depends_on = [fe_spbm_instance.remote]
}
data "fe_isis_global_settings" "this" {
  depends_on = [fe_isis_global_settings.home, fe_isis_global_settings.remote, fe_spbm_instance.home, fe_spbm_instance.remote]
}
`, server.URL, string(certificate), admin, peerSettings, admin, vlan, vlan+100, vlan, multicast, nickname)
	}
	initial := config("ON", true, 100, "2.00.07")
	withoutConfiguredPeers := strings.Replace(initial, peerSettings, "", 1)
	updated := config("OFF", false, 100, "2.00.08")
	replaced := config("OFF", false, 300, "2.00.08")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// IS-IS runs without a vIST.
			{Config: withoutConfiguredPeers, PlanOnly: true, ExpectNonEmptyPlan: true},
			// The plan does not read the vIST VLAN, which may not exist yet: the
			// apply refuses a wrong peer address (TestAccIsisVistErrors).
			{Config: strings.ReplaceAll(initial, `"192.0.2.2"`, `"192.0.2.1"`), PlanOnly: true, ExpectNonEmptyPlan: true},
			{Config: strings.ReplaceAll(initial, `"192.0.2.2"`, `"192.0.3.2"`), PlanOnly: true, ExpectNonEmptyPlan: true},
			{PreConfig: func() {
				mutex.Lock()
				defer mutex.Unlock()
				if vlanReads != 0 {
					t.Errorf("the plans read the vIST VLAN %d times", vlanReads)
				}
			}, Config: initial, Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fe_spbm_instance.home", "id", "7"),
				resource.TestCheckNoResourceAttr("fe_spbm_instance.home", "spbm_id"),
				resource.TestCheckResourceAttr("fe_spbm_instance.home", "multicast_enabled", "true"),
				resource.TestCheckResourceAttr("fe_spbm_instance.home", "origin", "CONFIG"),
				resource.TestCheckResourceAttr("fe_isis_global_settings.home", "sys_admin_state", "ON"),
				resource.TestCheckResourceAttr("fe_isis_global_settings.home", "peer_sys_id", "0011.2233.4455"),
				resource.TestCheckResourceAttr("fe_isis_global_settings.home", "peer_ip_address.address", "192.0.2.2"),
				resource.TestCheckResourceAttr("fe_isis_global_settings.home", "vist_vlan_id", "4000"),
				resource.TestCheckResourceAttr("fe_isis_global_settings.home", "virtual_bmac", "00:00:00:00:00:00"),
				resource.TestCheckResourceAttr("fe_isis_global_settings.remote", "lacp_smlt_sys_id", "00:00:00:00:00:00"),
				resource.TestCheckResourceAttr("data.fe_isis_global_settings.this", "virtual_bmac", "00:00:00:00:00:00"),
				resource.TestCheckResourceAttr("data.fe_isis_global_settings.this", "lacp_smlt_sys_id", "00:00:00:00:00:00"),
				resource.TestCheckResourceAttr("data.fe_spbm_instance.this", "spbm_instance.#", "2"),
				resource.TestCheckResourceAttr("data.fe_isis_global_settings.this", "isis_global_settings.#", "2"),
				resource.TestCheckResourceAttr("data.fe_isis_global_settings.this", "peer_sys_id", "0011.2233.4455"),
				resource.TestCheckResourceAttr("data.fe_isis_global_settings.this", "peer_ip_address.address", "192.0.2.2"),
				resource.TestCheckResourceAttr("data.fe_isis_global_settings.this", "vist_vlan_id", "4000"),
			)},
			{Config: initial, PlanOnly: true},
			// The switch only accepts a system ID while IS-IS is disabled.
			{Config: strings.Replace(initial, "area_type = \"HOME\"\n  sys_admin_state", "area_type = \"HOME\"\n  sys_id = \"0200.0011.0000\"\n  sys_admin_state", 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_isis_global_settings.home", plancheck.ResourceActionUpdate)}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fe_isis_global_settings.home", "sys_id", "0200.0011.0000"),
					resource.TestCheckResourceAttr("fe_isis_global_settings.home", "sys_admin_state", "ON"),
					func(*terraform.State) error {
						mutex.Lock()
						defer mutex.Unlock()
						if settings["HOME"]["sysId"] != "0200.0011.0000" || settings["HOME"]["sysAdminState"] != "ON" || settings["REMOTE"]["sysAdminState"] != "ON" {
							return fmt.Errorf("the device has %v and %v", settings["HOME"], settings["REMOTE"])
						}
						return nil
					},
				)},
			{Config: strings.Replace(initial, "vlans = [100, 200]", "vlans = [200, 100]", 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("fe_spbm_instance.home", plancheck.ResourceActionNoop),
					plancheck.ExpectResourceAction("fe_spbm_instance.remote", plancheck.ResourceActionNoop),
				}}},
			{Config: withoutConfiguredPeers, PlanOnly: true},
			{ResourceName: "fe_spbm_instance.home", ImportState: true, ImportStateId: "HOME/7", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "area_type"},
			{ResourceName: "fe_spbm_instance.remote", ImportState: true, ImportStateId: "REMOTE/7", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "area_type"},
			{ResourceName: "fe_isis_global_settings.home", ImportState: true, ImportStateId: "HOME", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "area_type"},
			{ResourceName: "fe_isis_global_settings.remote", ImportState: true, ImportStateId: "REMOTE", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "area_type"},
			{Config: updated, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction("fe_spbm_instance.home", plancheck.ResourceActionUpdate),
				plancheck.ExpectResourceAction("fe_spbm_instance.remote", plancheck.ResourceActionUpdate),
				plancheck.ExpectResourceAction("fe_isis_global_settings.home", plancheck.ResourceActionUpdate),
			}}, Check: resource.TestCheckResourceAttr("fe_spbm_instance.home", "multicast_enabled", "false")},
			{Config: replaced, PlanOnly: true, ExpectError: regexp.MustCompile(`Delete VLAN\s+before\s+de-associate\s+VLAN\s+from\s+SPBM\s+instance`), PreConfig: func() {
				mutex.Lock()
				defer mutex.Unlock()
				blockVlanRemoval = true
			}},
			{Config: replaced, PreConfig: func() {
				mutex.Lock()
				defer mutex.Unlock()
				blockVlanRemoval = false
			}, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction("fe_spbm_instance.home", plancheck.ResourceActionUpdate),
				plancheck.ExpectResourceAction("fe_spbm_instance.remote", plancheck.ResourceActionNoop),
			}}, Check: resource.TestCheckResourceAttr("fe_spbm_instance.home", "primary_vlan", "300")},
			{Config: replaced, PlanOnly: true},
		},
	})
	mutex.Lock()
	defer mutex.Unlock()
	if posts != 1 || deletes != 1 || len(instances) != 0 || settings["HOME"]["sysAdminState"] != "OFF" {
		t.Fatalf("destroy: posts=%d deletes=%d instances=%v settings=%v", posts, deletes, instances, settings)
	}
}

func TestAccSpbmNicknameServerPrefixNormalization(t *testing.T) {
	for _, test := range []struct {
		prefix, canonical string
	}{
		{"b.10.00", "B.10.00"},
		{"0.00.00", "A.00.00"},
		{"a.F0.00", "A.F0.00"},
	} {
		t.Run(test.prefix, func(t *testing.T) {
			var mutex sync.Mutex
			current := map[string]any{"enabled": true, "nicknameServerEnabled": true, "nicknameServerPrefix": "C.20.00", "spbmConfigMode": true}
			patches := 0
			server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				mutex.Lock()
				defer mutex.Unlock()
				writer.Header().Set("Content-Type", "application/json")
				switch {
				case request.Method == http.MethodGet && request.URL.Path == "/rest/openapi/v0/state/openapi":
					fmt.Fprint(writer, `{"application":"0.1.14.7"}`)
				case request.Method == http.MethodGet && request.URL.Path == "/rest/openapi/v0/state/system":
					fmt.Fprint(writer, `{"sysName":"7520-48YE-8CE-FabricEngine"}`)
				case request.Method == http.MethodGet && request.URL.Path == "/rest/openapi/v0/configuration/spbm":
					if err := json.NewEncoder(writer).Encode(current); err != nil {
						t.Error(err)
					}
				case request.Method == http.MethodPatch && request.URL.Path == "/rest/openapi/v0/configuration/spbm":
					patches++
					var body map[string]any
					if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					prefix, ok := body["nicknameServerPrefix"].(string)
					if !ok || prefix != test.canonical {
						t.Errorf("API prefix = %v, want canonical %q", body["nicknameServerPrefix"], test.canonical)
					}
					for name, value := range body {
						current[name] = value
					}
					prefix = strings.ToUpper(prefix)
					if prefix == "0.00.00" {
						prefix = "A.00.00"
					}
					current["nicknameServerPrefix"] = prefix
					writer.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
					writer.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
			config := func(prefix string) string {
				return fmt.Sprintf(`
provider "fe" {
  host    = %q
  token   = "test-token"
  ca_cert = %q
  retries = 0
}
resource "fe_spbm_global_settings" "test" {
  nickname_server_prefix = %q
}
`, server.URL, string(certificate), prefix)
			}
			checkDevice := func(wantPatches int) resource.TestCheckFunc {
				return func(_ *terraform.State) error {
					mutex.Lock()
					defer mutex.Unlock()
					if patches != wantPatches || current["nicknameServerPrefix"] != test.canonical {
						return fmt.Errorf("patches=%d, device prefix=%v; want patches=%d, prefix=%s", patches, current["nicknameServerPrefix"], wantPatches, test.canonical)
					}
					return nil
				}
			}
			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { acctest.PreCheck(t) },
				ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: config(test.prefix),
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr("fe_spbm_global_settings.test", "nickname_server_prefix", test.prefix),
							checkDevice(1),
						),
					},
					{Config: config(test.prefix), PlanOnly: true},
					{
						PreConfig: func() {
							mutex.Lock()
							defer mutex.Unlock()
							current["nicknameServerPrefix"] = "D.30.00"
						},
						Config: config(test.prefix),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fe_spbm_global_settings.test", plancheck.ResourceActionUpdate)},
						},
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr("fe_spbm_global_settings.test", "nickname_server_prefix", test.prefix),
							checkDevice(2),
						),
					},
					{Config: config(test.canonical), Check: checkDevice(2)},
				},
			})
		})
	}
}
