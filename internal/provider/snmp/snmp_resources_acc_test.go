// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package snmp_test

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	acctest "terraform-provider-fe/internal/acceptance_tests"
	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
)

const variables = `
variable "snmp_community" { default = "monitor-1" }
variable "snmp_auth_password" { default = "AuthPass-12345" }
variable "snmp_encryption_password" { default = "PrivPass-12345" }
`

// example returns a resource example with replacements (old, new, ...).
func example(t *testing.T, device *fakedevice.Device, name string, replacements ...string) string {
	t.Helper()
	config := acctest.Example(t, "resources/"+name+"/resource.tf")
	if i := strings.LastIndex(config, "variable \""); i >= 0 { // replaced by defaults
		config = config[i+strings.Index(config[i:], "\n}\n")+3:]
	}
	for i := 0; i < len(replacements); i += 2 {
		if !strings.Contains(config, replacements[i]) {
			t.Fatalf("the example does not contain %q", replacements[i])
		}
		config = strings.ReplaceAll(config, replacements[i], replacements[i+1])
	}
	return acctest.ProviderConfig(device) + variables + config
}

func test(t *testing.T, destroyed func() error, steps ...resource.TestStep) {
	t.Helper()
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             func(*terraform.State) error { return destroyed() },
		Steps:                    steps,
	})
}

func action(address string, want plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, want)}}
}

func expect(read func() string, want string) func() error {
	return func() error {
		if got := read(); got != want {
			return fmt.Errorf("the device has\n%s\nwant\n%s", got, want)
		}
		return nil
	}
}

func check(read func() string, want string) resource.TestCheckFunc {
	return acctest.CheckDevice(expect(read, want))
}

func TestAccSnmpSettings(t *testing.T) {
	device := fakedevice.New(t)
	const address = "fe_snmp_settings.this"
	read := func() string { s := device.SNMP(); return s.Name + "|" + s.Contact + "|" + s.Location }
	test(t, expect(read, "core-1||changed"),
		resource.TestStep{PlanOnly: true, Config: example(t, device, "fe_snmp_settings", "core-1", "core 1"), ExpectError: regexp.MustCompile(`white space`)},
		resource.TestStep{
			Config: example(t, device, "fe_snmp_settings"),
			Check: resource.ComposeAggregateTestCheckFunc(check(read, "core-1|noc@example.com|Building 1, rack 4"),
				resource.TestCheckResourceAttr(address, "enabled", "true"),
				resource.TestCheckResourceAttr(address, "engine_id", fakedevice.SNMPEngineID)),
		},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateId: "global", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "name"},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateId: "1", ExpectError: regexp.MustCompile(`must be exactly "global"`)},
		resource.TestStep{ // drift
			PreConfig:        func() { device.ChangeSNMP(func(s *fakedevice.SNMP) { s.Location = "moved" }) },
			Config:           example(t, device, "fe_snmp_settings"),
			ConfigPlanChecks: action(address, plancheck.ResourceActionUpdate),
			Check:            check(read, "core-1|noc@example.com|Building 1, rack 4"),
		},
		resource.TestStep{ // an empty value clears, a value left out stays
			Config: example(t, device, "fe_snmp_settings", "noc@example.com", "", "  name     = \"core-1\"\n", "", "Building 1, rack 4", "changed"),
			Check:  check(read, "core-1||changed"),
		},
	)
}

func TestAccSnmpGroup(t *testing.T) {
	device := fakedevice.New(t)
	const address = "fe_snmp_group.monitoring"
	read := func() string {
		var groups []string
		for _, g := range device.SNMP().Groups {
			if g.GroupName == "monitoring" {
				groups = append(groups, strings.Join([]string{g.VrName, g.SecurityLevel, g.ReadViewName, g.WriteViewName, g.NotifyViewName}, "|"))
			}
		}
		return strings.Join(groups, "\n")
	}
	level := func(model, level, view string) func() {
		return func() {
			device.ChangeSNMP(func(s *fakedevice.SNMP) {
				s.Groups = append(s.Groups, fakedevice.SNMPGroup{GroupName: "monitoring", VrName: "GlobalRouter", Model: model, SecurityLevel: level, ReadViewName: view})
			})
		}
	}
	remove := func() {
		device.ChangeSNMP(func(s *fakedevice.SNMP) { s.Groups = nil })
	}
	config := example(t, device, "fe_snmp_group")
	test(t, expect(read, ""),
		resource.TestStep{PlanOnly: true, Config: example(t, device, "fe_snmp_group", `"monitoring"
  sec`, `"a/b"
  sec`), ExpectError: regexp.MustCompile(`must not contain /`)},
		// The switch would add a security level to the existing group.
		resource.TestStep{PreConfig: level("3", "NO_AUTH_NO_PRIV", "org"), Config: config, ExpectError: regexp.MustCompile(`already exists`)},
		resource.TestStep{PreConfig: remove, Config: config, Check: check(read, "GlobalRouter|AUTH_PRIV|root||root")},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateId: "monitoring", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "name"},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateId: "monitoring/GlobalRouter", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "name"},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateId: "monitoring/", ExpectError: regexp.MustCompile(`Invalid SNMP group import ID`)},
		resource.TestStep{
			Config:           example(t, device, "fe_snmp_group", "AUTH_PRIV", "AUTH_NO_PRIV", `"root"`, `"org"`),
			ConfigPlanChecks: action(address, plancheck.ResourceActionReplace),
			Check:            check(read, "GlobalRouter|AUTH_NO_PRIV|org||org"),
		},
		// Empty entries for communities do not matter, a second level does.
		resource.TestStep{PreConfig: level("1", "NO_AUTH_NO_PRIV", ""), Config: example(t, device, "fe_snmp_group", "AUTH_PRIV", "AUTH_NO_PRIV", `"root"`, `"org"`), PlanOnly: true},
		resource.TestStep{PreConfig: level("3", "AUTH_PRIV", "root"), Config: config, ExpectError: regexp.MustCompile(`more than one security model or\s+level`)},
		resource.TestStep{PreConfig: remove, Config: config, ConfigPlanChecks: action(address, plancheck.ResourceActionCreate), Check: check(read, "GlobalRouter|AUTH_PRIV|root||root")},
	)
}

func TestAccSnmpV1V2(t *testing.T) {
	device := fakedevice.New(t)
	const address = "fe_snmp_v1v2.this"
	read := func() string {
		s := device.SNMP().V1V2
		lines := []string{fmt.Sprint(s.Enable)}
		for _, c := range s.Access {
			lines = append(lines, strings.Join([]string{c.Index, c.Community, c.GroupName, c.SecurityName, c.VrName}, "|"))
		}
		for _, r := range s.TrapReceiver {
			lines = append(lines, fmt.Sprintf("%s:%d|%s|%s|%t", r.IPAddress.Address, r.Port, r.Name, r.Version, r.Inform))
		}
		return strings.Join(lines, "\n")
	}
	const (
		communities = "monitoring|monitor-1|readgrp|readview|GlobalRouter\nmonitoringvrf512|monitor-1::512|readgrp|readview|MgmtRouter"
		configured  = "true\n" + communities + "\n192.0.2.10:162|readview|v2c|false"
	)
	config := example(t, device, "fe_snmp_v1v2")
	fails := func(expected string, replacements ...string) resource.TestStep {
		return resource.TestStep{PlanOnly: true, Config: example(t, device, "fe_snmp_v1v2", replacements...), ExpectError: regexp.MustCompile(expected)}
	}
	test(t, expect(read, "true"), // destroy removes the entries and leaves SNMP enabled
		fails(`(?s)not\s+contain white space.*not shown`, "var.snmp_community", `"a?b"`),
		fails(`Invalid secret`, "var.snmp_community", `"a::b"`),
		fails(`must be an IPv4 address and a\s+port`, "192.0.2.10:162", "192.0.2.10"),
		fails(`Unknown security name`, `"readview" #`, `"monitoring" #`),
		fails(`Informs are not available in SNMPv1`, `"v2c"`, "\"v1\"\n      inform = true"),
		resource.TestStep{Config: config, Check: check(read, configured)},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateId: "global", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "communities.%"},
		resource.TestStep{ // a community added on the switch is removed again
			PreConfig: func() {
				device.ChangeSNMP(func(s *fakedevice.SNMP) {
					s.V1V2.Access = append(s.V1V2.Access, fakedevice.SNMPCommunity{Index: "x", Community: "backdoor", GroupName: "v1v2grp", SecurityName: "initialview", VrName: "GlobalRouter"})
				})
			},
			Config: config, ConfigPlanChecks: action(address, plancheck.ResourceActionUpdate), Check: check(read, configured),
		},
		resource.TestStep{ // the same community for two receivers
			Config: example(t, device, "fe_snmp_v1v2", "\"v2c\"\n    }\n", "\"v2c\"\n      inform = true\n    }\n    \"192.0.2.10:1162\" = {\n      security_name = \"readview\"\n      version = \"v1\"\n    }\n"),
			Check:  resource.TestCheckResourceAttr(address, "trap_receivers.%", "2"),
		},
		resource.TestStep{
			Config: acctest.ProviderConfig(device) + "resource \"fe_snmp_v1v2\" \"this\" {\n  communities = {}\n  trap_receivers = {}\n}\n",
			Check:  check(read, "true"),
		},
		resource.TestStep{Config: config, Check: check(read, configured)},
	)
}

func TestAccSnmpV3(t *testing.T) {
	device := fakedevice.New(t)
	const address = "fe_snmp_v3.this"
	read := func() string {
		s := device.SNMP().V3
		lines := []string{fmt.Sprint(s.Enable)}
		for _, u := range s.Access {
			line := strings.Join([]string{u.Username, u.Type, u.GroupName}, "|")
			if u.AuthenticationPassword != nil {
				line += "|" + u.AuthenticationMethod + "|" + u.AuthenticationPassword.Value
			}
			if u.EncryptionPassword != nil {
				line += "|" + u.EncryptionMethod + "|" + u.EncryptionPassword.Value
			}
			lines = append(lines, line)
		}
		for _, r := range s.TrapReceiver {
			lines = append(lines, fmt.Sprintf("%s:%d|%s|%s|%t", r.IPAddress.Address, r.Port, r.Username, r.SecurityLevel, r.Inform))
		}
		return strings.Join(lines, "\n")
	}
	authentication := func(method, password string) string { return "|" + method + "|" + fakedevice.SNMPKey(method, password) }
	encryption := func(method, password string) string {
		return "|AES_128|" + fakedevice.SNMPKey(method, password)[:47]
	}
	const trap = "\n192.0.2.20:162|monitoring|AUTH_PRIV|false"
	configured := "true\nmonitoring|PRIV|monitoring" + authentication("SHA", "AuthPass-12345") + encryption("SHA", "PrivPass-12345") + trap
	config := example(t, device, "fe_snmp_v3")
	const authBlock = "      authentication = {\n        method   = \"SHA\"\n        password = var.snmp_auth_password\n      }\n"
	const encryptionBlock = "      encryption = {\n        method   = \"AES_128\"\n        password = var.snmp_encryption_password\n      }\n"
	fails := func(expected string, replacements ...string) resource.TestStep {
		return resource.TestStep{PlanOnly: true, Config: example(t, device, "fe_snmp_v3", replacements...), ExpectError: regexp.MustCompile(expected)}
	}
	test(t, expect(read, "true"), // destroy removes the entries and leaves SNMP enabled
		fails(`Encryption without authentication`, authBlock, ""),
		fails(`Unknown SNMPv3 user`, `username       = "monitoring"`, `username = "other"`),
		fails(`Invalid secret`, "var.snmp_auth_password", `"1234567"`),
		fails(`Invalid secret`, "var.snmp_auth_password", `"12345678?"`),
		resource.TestStep{Config: config, Check: check(read, configured)},
		resource.TestStep{
			ResourceName: address, ImportState: true, ImportStateId: "global", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "users.%",
			ImportStateVerifyIgnore: []string{"users.monitoring.authentication.password", "users.monitoring.encryption.password"},
		},
		resource.TestStep{ // a password changed on the switch
			PreConfig: func() {
				device.ChangeSNMP(func(s *fakedevice.SNMP) {
					s.V3.Access[0].AuthenticationPassword.Value = fakedevice.SNMPKey("SHA", "somebody-else")
				})
			},
			Config: config, ConfigPlanChecks: action(address, plancheck.ResourceActionUpdate), Check: check(read, configured),
		},
		resource.TestStep{ // another method also changes the encryption key
			Config: example(t, device, "fe_snmp_v3", `"SHA"`, `"MD5"`, "var.snmp_auth_password", `"AuthPass-67890"`),
			Check:  check(read, "true\nmonitoring|PRIV|monitoring"+authentication("MD5", "AuthPass-67890")+encryption("MD5", "PrivPass-12345")+trap),
		},
		resource.TestStep{
			Config: example(t, device, "fe_snmp_v3", encryptionBlock, "", `"AUTH_PRIV"
    }`, `"AUTH_NO_PRIV"
    }`),
			Check: check(read, "true\nmonitoring|AUTH|monitoring"+authentication("SHA", "AuthPass-12345")+strings.Replace(trap, "AUTH_PRIV", "AUTH_NO_PRIV", 1)),
		},
		resource.TestStep{ // refused by the switch, which then has no users
			PreConfig: func() {
				device.FailNext("PUT", "/v0/configuration/snmp/v3", 422, 1)
			},
			Config: config, ExpectError: regexp.MustCompile(`may have no SNMPv3 users`),
		},
		resource.TestStep{Config: config, Check: check(read, configured)},
	)
}

func TestAccSnmpSameReceiver(t *testing.T) {
	device := fakedevice.New(t)
	config := example(t, device, "fe_snmp_v1v2", "192.0.2.10", "192.0.2.20") + acctest.Example(t, "resources/fe_snmp_group/resource.tf")
	v3 := example(t, device, "fe_snmp_v3")
	config += strings.Replace(v3[strings.Index(v3, "# The user"):], "\" {\n", "\" {\n  depends_on = [fe_snmp_v1v2.this]\n", 1)
	test(t, func() error { return nil }, resource.TestStep{Config: config, ExpectError: regexp.MustCompile(`Duplicate target address`)})
}

// summary returns what the SNMP versions share and own on the device: whether
// each is enabled, the communities, the v1/v2c trap receivers and the users.
func summary(device *fakedevice.Device) func() string {
	return func() string {
		s := device.SNMP()
		var communities, receivers, users []string
		for _, c := range s.V1V2.Access {
			communities = append(communities, c.Index+"="+c.Community)
		}
		for _, r := range s.V1V2.TrapReceiver {
			receivers = append(receivers, fmt.Sprintf("%s:%d/%s/%t", r.IPAddress.Address, r.Port, r.Version, r.Inform))
		}
		for _, u := range s.V3.Access {
			users = append(users, u.Username+"/"+u.Type)
		}
		for _, r := range s.V3.TrapReceiver {
			users = append(users, fmt.Sprintf("%s:%d", r.IPAddress.Address, r.Port))
		}
		slices.Sort(communities)
		slices.Sort(receivers)
		return fmt.Sprintf("v1v2 %t, v3 %t\n%s\n%s\n%s", s.V1V2.Enable, s.V3.Enable, strings.Join(communities, ","), strings.Join(receivers, ","), strings.Join(users, ","))
	}
}

func setEnabled(device *fakedevice.Device, enabled bool) {
	device.ChangeSNMP(func(s *fakedevice.SNMP) { s.V1V2.Enable, s.V3.Enable = enabled, enabled })
	device.ResetRequests()
}

const (
	summaryCommunities = "monitoring=monitor-1,monitoringvrf512=monitor-1::512"
	summaryUsers       = "monitoring/PRIV,192.0.2.20:162"
)

// TestAccSnmpVersionsTogether covers the one setting of the switch that enables
// all SNMP versions: fe_snmp_v1v2 and fe_snmp_v3 leave it as it is, also when
// one of them is destroyed, and do not touch each other's entries.
func TestAccSnmpVersionsTogether(t *testing.T) {
	device := fakedevice.New(t)
	read := summary(device)
	v1v2 := example(t, device, "fe_snmp_v1v2")
	v3 := example(t, device, "fe_snmp_v3")
	v3 = v3[strings.Index(v3, "resource \"fe_snmp_group\""):]
	const receiver = "192.0.2.10:162/v2c/false"
	state := func(enabled bool, communities, receivers, users string) string {
		return fmt.Sprintf("v1v2 %t, v3 %t\n%s\n%s\n%s", enabled, enabled, communities, receivers, users)
	}
	test(t, expect(read, state(true, "", "", "")),
		resource.TestStep{ // SNMP is disabled and stays so; the plan after the apply is empty
			PreConfig: func() { setEnabled(device, false) },
			Config:    v1v2 + v3, Check: check(read, state(false, summaryCommunities, receiver, summaryUsers)),
		},
		resource.TestStep{Config: v1v2, Check: check(read, state(false, summaryCommunities, receiver, ""))},
		resource.TestStep{
			PreConfig: func() { setEnabled(device, true) },
			Config:    v1v2 + v3, Check: check(read, state(true, summaryCommunities, receiver, summaryUsers)),
		},
		resource.TestStep{PlanOnly: true, Config: v1v2 + v3},
		// Destroying one version leaves SNMP enabled and the other version as it is.
		resource.TestStep{Config: v1v2, Check: check(read, state(true, summaryCommunities, receiver, ""))},
		resource.TestStep{Config: v1v2 + v3, Check: check(read, state(true, summaryCommunities, receiver, summaryUsers))},
		resource.TestStep{Config: acctest.ProviderConfig(device) + variables + v3, Check: check(read, state(true, "", "", summaryUsers))},
	)
}

// TestAccSnmpEnabled covers enabled of fe_snmp_settings: it sets the switch
// for all versions and keeps the communities, trap receivers and users.
func TestAccSnmpEnabled(t *testing.T) {
	device := fakedevice.New(t)
	const address = "fe_snmp_settings.this"
	read := summary(device)
	// A receiver with version v1 as well: the switch refuses inform for it.
	versions := example(t, device, "fe_snmp_v1v2", "\"v2c\"\n    }\n", "\"v2c\"\n      inform = true\n    }\n    \"192.0.2.10:1162\" = {\n      security_name = \"readview\"\n      version = \"v1\"\n    }\n")
	v3 := example(t, device, "fe_snmp_v3")
	versions += v3[strings.Index(v3, "resource \"fe_snmp_group\""):]
	settings := func(replacements ...string) string {
		config := example(t, device, "fe_snmp_settings", replacements...)
		return versions + config[strings.Index(config, "resource \"fe_snmp_settings\""):]
	}
	const enabledLine = "\n  # One setting for SNMPv1, SNMPv2c and SNMPv3.\n  enabled = true\n"
	state := func(enabled bool) string {
		return fmt.Sprintf("v1v2 %t, v3 %t\n%s\n192.0.2.10:1162/v1/false,192.0.2.10:162/v2c/true\n%s", enabled, enabled, summaryCommunities, summaryUsers)
	}
	puts := func(want int) resource.TestCheckFunc {
		return resource.ComposeAggregateTestCheckFunc(
			acctest.CheckRequestCount(device, "PUT", "/v0/configuration/snmp/v1v2", want),
			acctest.CheckRequestCount(device, "PUT", "/v0/configuration/snmp/v3", 0))
	}
	test(t, expect(read, "v1v2 true, v3 true\n\n\n"),
		resource.TestStep{ // created together with the versions, in any order
			Config: settings("enabled = true", "enabled = false"),
			Check:  resource.ComposeAggregateTestCheckFunc(check(read, state(false)), resource.TestCheckResourceAttr(address, "enabled", "false")),
		},
		resource.TestStep{
			PreConfig: device.ResetRequests, Config: settings(), ConfigPlanChecks: action(address, plancheck.ResourceActionUpdate),
			Check: resource.ComposeAggregateTestCheckFunc(check(read, state(true)), resource.TestCheckResourceAttr(address, "enabled", "true"), puts(1)),
		},
		resource.TestStep{ // another setting does not send the communities again
			PreConfig: device.ResetRequests, Config: settings("rack 4", "rack 5"), ConfigPlanChecks: action(address, plancheck.ResourceActionUpdate),
			Check: resource.ComposeAggregateTestCheckFunc(check(read, state(true)), puts(0)),
		},
		resource.TestStep{ // left out: the value of the switch stays, also when it changes there
			PreConfig:        func() { setEnabled(device, false) },
			Config:           settings("rack 4", "rack 5", enabledLine, ""),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			Check:            resource.ComposeAggregateTestCheckFunc(check(read, state(false)), resource.TestCheckResourceAttr(address, "enabled", "false"), puts(0)),
		},
		resource.TestStep{ // drift
			PreConfig: device.ResetRequests, Config: settings("rack 4", "rack 5"), ConfigPlanChecks: action(address, plancheck.ResourceActionUpdate),
			Check: resource.ComposeAggregateTestCheckFunc(check(read, state(true)), puts(1)),
		},
	)
}

// TestAccSnmpEnabledLeftOut creates fe_snmp_settings without enabled on a
// switch with SNMP disabled: it stays disabled.
func TestAccSnmpEnabledLeftOut(t *testing.T) {
	device := fakedevice.New(t)
	read := summary(device)
	const disabled = "v1v2 false, v3 false\nfirst=public,firstisisRemote=public::isisRemote,firstvrf512=public::512,second=private," +
		"secondisisRemote=private::isisRemote,secondvrf512=private::512\n\ninitial/NO_AUTH"
	test(t, expect(read, disabled), resource.TestStep{
		PreConfig: func() { setEnabled(device, false) },
		Config:    example(t, device, "fe_snmp_settings", "\n  # One setting for SNMPv1, SNMPv2c and SNMPv3.\n  enabled = true\n", ""),
		Check: resource.ComposeAggregateTestCheckFunc(check(read, disabled), resource.TestCheckResourceAttr("fe_snmp_settings.this", "enabled", "false"),
			acctest.CheckRequestCount(device, "PUT", "/v0/configuration/snmp/v1v2", 0)),
	})
}

func TestAccSnmpDataSource(t *testing.T) {
	device := fakedevice.New(t)
	source := acctest.Example(t, "data-sources/fe_snmp/data-source.tf")
	without := func(names ...knownvalue.Check) []statecheck.StateCheck {
		return []statecheck.StateCheck{statecheck.ExpectKnownOutputValue("snmp_users_without_authentication", knownvalue.TupleExact(names))}
	}
	const address = "data.fe_snmp.this"
	test(t, func() error { return nil },
		resource.TestStep{ // factory settings
			Config: acctest.ProviderConfig(device) + source, ConfigStateChecks: without(knownvalue.StringExact("initial")),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(address, "enabled", "true"),
				resource.TestCheckResourceAttr(address, "communities.#", "2"),
				resource.TestCheckResourceAttr(address, "communities.0.index", "first"),
				resource.TestCheckResourceAttr(address, "engine_id", fakedevice.SNMPEngineID),
				resource.TestCheckResourceAttr(address, "views.0.oids.0", "+1.3"),
				resource.TestCheckTypeSetElemNestedAttrs(address, "groups.*", map[string]string{"name": "initial", "model": "3", "security_level": "AUTH_PRIV", "read_view": "root"}),
			),
		},
		resource.TestStep{
			Config: example(t, device, "fe_snmp_v3") + strings.Replace(source, "{}", "{\n  depends_on = [fe_snmp_v3.this]\n}", 1), ConfigStateChecks: without(),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(address, "users.0.encryption_method", "AES_128"),
				resource.TestCheckTypeSetElemNestedAttrs(address, "trap_receivers.*", map[string]string{"ip_address": "192.0.2.20", "port": "162", "version": "v3", "security_name": "monitoring"}),
			),
		},
	)
}
