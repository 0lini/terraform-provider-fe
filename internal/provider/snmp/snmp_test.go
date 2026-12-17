// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package snmp

import (
	"context"
	"encoding/hex"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
)

// TestLocalizedKey uses the examples of RFC 3414, A.3.
func TestLocalizedKey(t *testing.T) {
	for method, want := range map[string]string{
		"MD5": "526f5eed9fcce26f8964c2930787d82b",
		"SHA": "6695febc9288e36282235fc7151f128497b38f3f",
	} {
		key, err := localizedKey(method, "maplesyrup", "00:00:00:00:00:00:00:00:00:00:00:02")
		if err != nil || hex.EncodeToString(key) != want {
			t.Errorf("%s: got %x, %v, want %s", method, key, err, want)
		}
	}
	// Read from a switch: the encryption key has 16 bytes.
	const engineID = "80:00:08:E0:03:0C:BB:4C:B8:00:00"
	stored := &snmpSecret{IsEncrypted: true, Value: "fd:14:68:b5:f3:df:6c:ab:65:96:7a:a3:dd:5c:a4:aa"}
	if !passwordMatches("SHA", "PrivPass-12345", engineID, stored) || passwordMatches("SHA", "PrivPass-12346", engineID, stored) ||
		passwordMatches("MD5", "PrivPass-12345", engineID, stored) || passwordMatches("SHA", "", engineID, stored) ||
		passwordMatches("SHA", "PrivPass-12345", engineID, nil) || passwordMatches("SHA", "PrivPass-12345", engineID, &snmpSecret{Value: "****"}) {
		t.Error("a password is not compared correctly")
	}
}

func TestWithoutDerived(t *testing.T) {
	entry := func(index, community, vrf string) snmpCommunity {
		return snmpCommunity{Index: index, Community: community, VrName: vrf}
	}
	got := withoutDerived([]snmpCommunity{
		entry("firstvrf512", "public::512", "MgmtRouter"), entry("first", "public", defaultVRF), entry("firstisisRemote", "public::isisRemote", "isisRemote"),
		entry("firstother", "other", "MgmtRouter"), entry("mgmt", "public2::512", "MgmtRouter"),
	})
	want := []snmpCommunity{entry("first", "public", defaultVRF), entry("firstother", "other", "MgmtRouter"), entry("mgmt", "public2::512", "MgmtRouter")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestWithEnable checks the request that enables or disables SNMP: it keeps
// the entries and has no inform for v1, which the switch refuses.
func TestWithEnable(t *testing.T) {
	no, yes := false, true
	receiver := func(version string, inform *bool) snmpTrap {
		return setReceiver(snmpTrap{Name: "readview", Version: version, Inform: inform}, "192.0.2.10:162")
	}
	current := snmpV1V2{
		Enable:       true,
		Access:       []snmpCommunity{{Index: "mon", Community: "secret", GroupName: "readgrp", SecurityName: "readview", VrName: defaultVRF}},
		TrapReceiver: []snmpTrap{receiver(versionV1, &no), receiver("v2c", &yes), receiver("v2c", &no)},
	}
	want := snmpV1V2{Access: current.Access, TrapReceiver: []snmpTrap{receiver(versionV1, nil), receiver("v2c", &yes), receiver("v2c", &no)}}
	if got := withEnable(current, false); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if current.TrapReceiver[0].Inform == nil {
		t.Error("the settings read from the switch were changed")
	}
	// The lists are never left out: the switch would be asked for null.
	if got := withEnable(snmpV1V2{}, true); !got.Enable || got.Access == nil || got.TrapReceiver == nil {
		t.Errorf("got %+v", got)
	}
}

// TestLock checks that only one caller at a time holds the lock of a switch,
// and that switches do not wait for each other.
func TestLock(t *testing.T) {
	first, second := &client.Client{}, &client.Client{}
	unlockSecond := lock(second)
	defer unlockSecond() // held all the time: first must not wait for it
	count := 0
	var group sync.WaitGroup
	for range 50 {
		group.Add(1)
		go func() {
			defer group.Done()
			defer lock(first)()
			read := count // the race detector reports this without the lock
			runtime.Gosched()
			count = read + 1
		}()
	}
	group.Wait()
	if count != 50 {
		t.Errorf("got %d, want 50: two callers had the lock at once", count)
	}
}

func TestValidators(t *testing.T) {
	valid := func(value string, validators ...validator.String) bool {
		var response validator.StringResponse
		for _, v := range validators {
			v.ValidateString(context.Background(), validator.StringRequest{Path: path.Root("x"), ConfigValue: types.StringValue(value)}, &response)
		}
		return !response.Diagnostics.HasError()
	}
	for value, want := range map[string]bool{
		"192.0.2.10:162": true, "192.0.2.10:65535": true, "192.0.2.10": false, "192.0.2.10:0": false, "192.0.2.10:0162": false,
		"192.0.2.10:65536": false, "300.0.2.10:162": false, "[2001:db8::1]:162": false, "nms:162": false, "": false,
	} {
		if valid(value, receiverValidator{}) != want {
			t.Errorf("receiver %q: want valid %t", value, want)
		}
	}
	for value, want := range map[string]bool{"a": true, `a"b/c#ä`: true, strings.Repeat("a", 32): true, strings.Repeat("a", 33): false, "": false, "a b": false, "a?b": false} {
		if valid(value, name(32)...) != want {
			t.Errorf("name %q: want valid %t", value, want)
		}
	}
	for value, want := range map[string][2]bool{ // community, password
		"a": {true, false}, "12345678": {true, true}, "12345678@": {false, true}, "12345678::": {false, true}, "12345678:": {true, true},
		"1234 5678": {false, false}, "12345678?": {false, false}, "": {false, false}, strings.Repeat("a", 33): {false, false},
	} {
		if got := [2]bool{valid(value, secretValidator{min: 1, isCommunity: true}), valid(value, secretValidator{min: 8})}; got != want {
			t.Errorf("secret %q: got valid %v, want %v", value, got, want)
		}
	}
	entry := setReceiver(snmpTrap{Username: "u"}, "192.0.2.10:1162")
	if receiverKey(entry) != "192.0.2.10:1162" || entry.IPAddress.Type != "IPv4" || entry.Username != "u" {
		t.Errorf("got %+v", entry)
	}
}
