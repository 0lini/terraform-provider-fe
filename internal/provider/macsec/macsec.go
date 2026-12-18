// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

// Package macsec manages MACsec (IEEE 802.1AE): the global setting, the
// connectivity associations, the MKA profiles and the settings of each port.
//
// It was written from the OpenAPI definition and from requests to a virtual
// Fabric Engine 9.4.0.0 WITHOUT a MACsec license ("measured" in the comments
// below). That switch refuses to create a connectivity association or an MKA
// profile and to assign one to a port, so nothing here was tested against a
// switch that has MACsec configured. Comments say "not verified" where the
// code depends on behaviour nobody has seen.
package macsec

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
)

const (
	// macsecPath returns the whole MACsec configuration.
	macsecPath       = "/v0/configuration/macsec"
	globalPath       = macsecPath + "/global"
	associationsPath = macsecPath + "/connectivity-associations"
	profilesPath     = macsecPath + "/mka/profiles"
	portsStatePath   = "/v0/state/macsec/ports"

	typeStatic = "STATIC"
	typeMKA    = "MKA"
)

// licenseNote and untestedNote end the description of every MACsec resource.
const (
	licenseNote = "MACsec needs a license on the switch: without one the switch refuses the request with " +
		"`Operation not allowed without a proper license file installed`."
	untestedNote = "This resource was written from the API definition and has not been tested against a switch with a MACsec license."
)

// portName is the pattern fe_autosense_port uses for its import ID: the
// PortName pattern of the OpenAPI, which the MACsec port endpoint refers to,
// with the two names that resource adds. Which of these ports support MACsec
// is left to the switch.
var portName = regexp.MustCompile(`^((\d{1,3}):(\d{1,3}):?(\d{1,2})?|(\d{1,3}):(s\d)|ge\d{1,3}|wifi\d{1,3}|wifi\d{1,2}\.\d{1,2}|([1-8]:)?mgt0|([1-8]:)?mgmt|([1-8]):(stack[1-2])|eth(\d{0,7})|pse\d{1,3}|agg0|red0|iotgw|cpp)$`)

func associationPath(name types.String) string {
	return associationsPath + "/" + url.PathEscape(name.ValueString())
}

func profilePath(id types.Int64) string {
	return profilesPath + "/" + strconv.FormatInt(id.ValueInt64(), 10)
}

func portPath(port types.String) string {
	return macsecPath + "/ports/" + url.PathEscape(port.ValueString())
}

// readGlobal returns the global setting. The endpoint returns the whole
// MACsec configuration; the rest of it is ignored here.
func readGlobal(ctx context.Context, apiClient *client.Client) (types.Bool, error) {
	var settings struct {
		Enabled *bool `json:"enabled"`
	}
	if err := apiClient.Do(ctx, http.MethodGet, macsecPath, nil, &settings); err != nil {
		return types.BoolNull(), err
	}
	return types.BoolPointerValue(settings.Enabled), nil
}

// portList converts the ports the device lists for an association or a
// profile. A missing list is stored as an empty one.
func portList(ports []string) types.List {
	values := make([]attr.Value, len(ports))
	for index, port := range ports {
		values[index] = types.StringValue(port)
	}
	return types.ListValueMust(types.StringType, values)
}

// knownBool, knownInt64 and knownString return the value of a planned
// setting, or nil when it is null or unknown and must be left out of the
// request.
func knownBool(value types.Bool) *bool {
	if value.IsUnknown() {
		return nil
	}
	return value.ValueBoolPointer()
}

func knownInt64(value types.Int64) *int64 {
	if value.IsUnknown() {
		return nil
	}
	return value.ValueInt64Pointer()
}

func knownString(value types.String) *string {
	if value.IsUnknown() {
		return nil
	}
	return value.ValueStringPointer()
}
