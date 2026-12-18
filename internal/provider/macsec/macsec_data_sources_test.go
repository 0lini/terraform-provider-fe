// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package macsec

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"

	genMacsec "terraform-provider-fe/internal/provider/macsec/generated/datasource_macsec"
	genPortsState "terraform-provider-fe/internal/provider/macsec/generated/datasource_macsec_ports_state"
)

// TestMacsecDataSourceDescriptions finds attributes missing in
// attributeDescriptions, and any attribute that could hold a key.
func TestMacsecDataSourceDescriptions(t *testing.T) {
	ctx := context.Background()
	for _, factory := range []func() datasource.DataSource{NewMacsecDataSource, NewMacsecPortsStateDataSource} {
		var response datasource.SchemaResponse
		factory().Schema(ctx, datasource.SchemaRequest{}, &response)
		if diagnostics := response.Schema.ValidateImplementation(ctx); diagnostics.HasError() {
			t.Fatal(diagnostics)
		}
		var check func(parent string, attributes map[string]datasourceschema.Attribute)
		check = func(parent string, attributes map[string]datasourceschema.Attribute) {
			for name, attribute := range attributes {
				if attribute.GetMarkdownDescription() == "" {
					t.Errorf("%s.%s has no description", parent, name)
				}
				if parent == "key" && name == "value" {
					t.Error("the data source must not have an attribute for the key value")
				}
				switch typed := attribute.(type) {
				case datasourceschema.SingleNestedAttribute:
					check(name, typed.Attributes)
				case datasourceschema.ListNestedAttribute:
					check(name, typed.NestedObject.Attributes)
				case datasourceschema.SetNestedAttribute:
					check(name, typed.NestedObject.Attributes)
				}
			}
		}
		check(response.Schema.MarkdownDescription, response.Schema.Attributes)
	}
}

func decode(t *testing.T, body string) any {
	t.Helper()
	var response any
	if err := json.Unmarshal([]byte(body), &response); err != nil {
		t.Fatal(err)
	}
	return response
}

// TestMacsecConfigurationValue converts a configuration with every kind of
// entry. The key must not be in the result, whatever the device returns.
func TestMacsecConfigurationValue(t *testing.T) {
	ctx := context.Background()
	const secret = "0123456789abcdef0123456789abcdef"
	value, err := terraformValue(ctx, genMacsec.MacsecDataSourceSchema(ctx).Type(), decode(t, `{
		"enabled": true,
		"connectivityAssociations": [{"name": "uplink-ca", "key": {"value": "`+secret+`", "parity": "ODD"}, "ports": ["1:1"]}],
		"mkaProfiles": [{"id": 1, "name": "p1", "cipherSuite": "GCM_AES_128", "includeSCIEnabled": true, "offsetValue": "NONE",
			"replayProtectEnabled": false, "replayProtectWindow": 0, "ports": []}],
		"ports": [
			{"port": "1:1", "macsecType": "STATIC", "connectivityAssociation": "uplink-ca", "enabled": true, "encryptionEnabled": true,
				"cipherSuite": "GCM_AES_256", "offsetValue": "NONE"},
			{"port": "1:2"}
		]}`))
	if err != nil {
		t.Fatal(err)
	}
	text := value.String()
	if strings.Contains(text, secret) {
		t.Fatal("the key value is in the data source")
	}
	for _, expected := range []string{`"uplink-ca"`, `"ODD"`, `"include_sci_enabled":tftypes.Bool<"true">`, `"GCM_AES_256"`, `"1:2"`} {
		if !strings.Contains(text, expected) {
			t.Errorf("the value lacks %s: %s", expected, text)
		}
	}
}

// TestMacsecPortsStateValue: the answer of the measured switch, which has no
// status, and one with a status.
func TestMacsecPortsStateValue(t *testing.T) {
	ctx := context.Background()
	response := map[string]any{"macsec_ports_state": decode(t, `[
		{"port": "1:1", "rxSCOKPkts": 0, "txSCEncryptedPkts": 0},
		{"port": "1:2", "status": "SECURED", "rxSCOKPkts": 7, "txSCEncryptedPkts": 9}]`)}
	value, err := terraformValue(ctx, genPortsState.MacsecPortsStateDataSourceSchema(ctx).Type(), response)
	if err != nil {
		t.Fatal(err)
	}
	text := value.String()
	for _, expected := range []string{`"status":tftypes.String<null>`, `"status":tftypes.String<"SECURED">`, `"rx_sc_ok_pkts":tftypes.Number<"7">`, `"tx_sc_encrypted_pkts":tftypes.Number<"9">`} {
		if !strings.Contains(text, expected) {
			t.Errorf("the value lacks %s: %s", expected, text)
		}
	}
}
