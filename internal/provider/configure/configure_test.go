// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package configure

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"terraform-provider-fe/internal/provider/client"
)

func TestClient(t *testing.T) {
	apiClient := client.New("https://device", "user", "password", false)

	var diagnostics diag.Diagnostics
	if got := Client(apiClient, &diagnostics); got != apiClient || diagnostics.HasError() {
		t.Fatalf("client provider data: got %v, %v", got, diagnostics)
	}
	if got := Client(nil, &diagnostics); got != nil || diagnostics.HasError() {
		t.Fatalf("nil provider data must return nil without an error: got %v, %v", got, diagnostics)
	}
	if got := Client("not a client", &diagnostics); got != nil || !diagnostics.HasError() ||
		diagnostics[0].Summary() != "Unexpected provider data" || diagnostics[0].Detail() != "got string" {
		t.Fatalf("wrong provider data type: got %v, %v", got, diagnostics)
	}
}

func TestReady(t *testing.T) {
	var diagnostics diag.Diagnostics
	if !Ready(client.New("https://device", "", "", false), &diagnostics) || diagnostics.HasError() {
		t.Fatalf("configured client: %v", diagnostics)
	}
	if Ready(nil, &diagnostics) || !diagnostics.HasError() || diagnostics[0].Summary() != "Provider not configured" {
		t.Fatalf("nil client: %v", diagnostics)
	}
}
