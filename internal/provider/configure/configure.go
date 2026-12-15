// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

// Package configure holds the Configure plumbing shared by every resource,
// data source and action: taking the API client from the provider data and
// the "Provider not configured" check before a request.
package configure

import (
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"terraform-provider-fe/internal/provider/client"
)

// Client returns the API client the provider passed in providerData. Nil
// provider data is normal before the provider is configured (for example
// during validation) and returns nil without a diagnostic; any other type is
// an error.
func Client(providerData any, diagnostics *diag.Diagnostics) *client.Client {
	if providerData == nil {
		return nil
	}
	apiClient, ok := providerData.(*client.Client)
	if !ok {
		diagnostics.AddError("Unexpected provider data", fmt.Sprintf("got %T", providerData))
		return nil
	}
	return apiClient
}

// Ready reports whether apiClient can be used, and adds the "Provider not
// configured" error when it cannot.
func Ready(apiClient *client.Client, diagnostics *diag.Diagnostics) bool {
	if apiClient == nil {
		diagnostics.AddError("Provider not configured", "The provider client was not configured. Ensure the fe provider is configured before using this resource or data source.")
		return false
	}
	return true
}
