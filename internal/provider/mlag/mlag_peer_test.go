// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package mlag

import (
	"reflect"
	"testing"
)

func TestTerraformNames(t *testing.T) {
	got := terraformNames(map[string]any{"peerSysId": "a", "counters": map[string]any{"helloTimeouts": 1}})
	if want := map[string]any{"peer_sys_id": "a", "counters": map[string]any{"hello_timeouts": 1}}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
