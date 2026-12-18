// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package macsec

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	gen "terraform-provider-fe/internal/provider/macsec/generated/resource_macsec_mka_profile"
)

func schemaOf(t *testing.T, r resource.Resource) resourceschema.Schema {
	t.Helper()
	var response resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &response)
	if diagnostics := response.Schema.ValidateImplementation(context.Background()); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	return response.Schema
}

// TestMacsecResourceDescriptions: every resource says that it needs a license
// and was not tested with one, and describes every attribute.
func TestMacsecResourceDescriptions(t *testing.T) {
	for name, factory := range map[string]func() resource.Resource{
		"global": NewMacsecGlobalSettingsResource, "association": NewMacsecConnectivityAssociationResource,
		"profile": NewMacsecMkaProfileResource, "port": NewMacsecPortResource,
	} {
		schema := schemaOf(t, factory())
		for _, note := range []string{licenseNote, untestedNote} {
			if !strings.Contains(schema.MarkdownDescription, note) {
				t.Errorf("%s: the description lacks %q", name, note)
			}
		}
		var check func(parent string, attributes map[string]resourceschema.Attribute)
		check = func(parent string, attributes map[string]resourceschema.Attribute) {
			for attribute, definition := range attributes {
				if definition.GetMarkdownDescription() == "" {
					t.Errorf("%s: %s%s has no description", name, parent, attribute)
				}
				if nested, ok := definition.(resourceschema.SingleNestedAttribute); ok {
					check(attribute+".", nested.Attributes)
				}
			}
		}
		check("", schema.Attributes)
	}
}

func TestMacsecConnectivityAssociationResourceSchema(t *testing.T) {
	ctx := context.Background()
	attributes := schemaOf(t, NewMacsecConnectivityAssociationResource()).Attributes
	name, ok := attributes["name"].(resourceschema.StringAttribute)
	if !ok || !name.Required || len(name.PlanModifiers) != 1 || len(name.Validators) != 1 {
		t.Fatalf("name must be a required, validated string that forces a replacement: %+v", name)
	}
	for value, valid := range map[string]bool{"": false, "abcd": false, "abcde": true, strings.Repeat("n", 32): true, strings.Repeat("n", 33): false} {
		var response validator.StringResponse
		name.Validators[0].ValidateString(ctx, validator.StringRequest{Path: path.Root("name"), ConfigValue: types.StringValue(value)}, &response)
		if response.Diagnostics.HasError() == valid {
			t.Errorf("name %q: valid = %t, want %t", value, !valid, valid)
		}
	}
	key, ok := attributes["key"].(resourceschema.SingleNestedAttribute)
	if !ok || !key.Required || len(key.PlanModifiers) != 0 {
		t.Fatalf("key must be a required nested attribute without plan modifiers of its own: %+v", key)
	}
	value, ok := key.Attributes["value"].(resourceschema.StringAttribute)
	if !ok || !value.Required || !value.Sensitive || len(value.PlanModifiers) != 1 || len(value.Validators) != 1 {
		t.Fatalf("key.value must be required, sensitive, not empty, and force a replacement: %+v", value)
	}
	for _, optional := range []string{"parity", "encrypted"} {
		attribute := key.Attributes[optional]
		if attribute == nil || !attribute.IsOptional() || attribute.IsComputed() || attribute.IsSensitive() {
			t.Errorf("key.%s must be optional and not computed", optional)
		}
	}
	if parity, ok := key.Attributes["parity"].(resourceschema.StringAttribute); !ok || len(parity.PlanModifiers) != 1 {
		t.Error("key.parity must force a replacement")
	}
	if encrypted, ok := key.Attributes["encrypted"].(resourceschema.BoolAttribute); !ok || len(encrypted.PlanModifiers) != 1 {
		t.Error("key.encrypted must force a replacement")
	}
	if ports := attributes["ports"]; ports == nil || !ports.IsComputed() || ports.IsOptional() {
		t.Error("ports must be read-only")
	}
}

func TestMacsecMkaProfileResourceSchema(t *testing.T) {
	ctx := context.Background()
	attributes := schemaOf(t, NewMacsecMkaProfileResource()).Attributes
	id, ok := attributes["id"].(resourceschema.Int64Attribute)
	if !ok || !id.Required || len(id.PlanModifiers) != 1 || len(id.Validators) != 1 {
		t.Fatalf("id must be a required, validated integer that forces a replacement: %+v", id)
	}
	name, ok := attributes["name"].(resourceschema.StringAttribute)
	if !ok || !name.Required || len(name.PlanModifiers) != 1 || len(name.Validators) != 1 {
		t.Fatalf("name must be a required, validated string that forces a replacement: %+v", name)
	}
	for _, setting := range []string{"include_sci_enabled", "offset_value", "replay_protect_enabled", "replay_protect_window"} {
		if attribute := attributes[setting]; attribute == nil || !attribute.IsOptional() || !attribute.IsComputed() {
			t.Errorf("%s must be optional and computed", setting)
		}
	}
	// The device refuses cipherSuite in a profile, so it must not be configurable.
	for _, readOnly := range []string{"cipher_suite", "ports"} {
		if attribute := attributes[readOnly]; attribute == nil || !attribute.IsComputed() || attribute.IsOptional() {
			t.Errorf("%s must be read-only", readOnly)
		}
	}
	// No schema default: a setting left out must keep the switch's value.
	if window, ok := attributes["replay_protect_window"].(resourceschema.Int64Attribute); !ok || window.Default != nil || len(window.Validators) != 1 {
		t.Fatal("replay_protect_window needs exactly one validator and no default")
	} else {
		for value, valid := range map[int64]bool{-1: false, 0: true, 1: false, 3: false, 4: false, 5: true, 500: true, 501: false} {
			var response validator.Int64Response
			window.Validators[0].ValidateInt64(ctx, validator.Int64Request{Path: path.Root("replay_protect_window"), ConfigValue: types.Int64Value(value)}, &response)
			if response.Diagnostics.HasError() == valid {
				t.Errorf("replay_protect_window %d: valid = %t, want %t", value, !valid, valid)
			}
		}
	}
}

func TestMacsecProfileUpdate(t *testing.T) {
	settings := func(body string) (result profileSettings) {
		if err := json.Unmarshal([]byte(body), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	const current = `{"id":1,"name":"p1","includeSCIEnabled":true,"offsetValue":"NONE","replayProtectEnabled":false,"replayProtectWindow":0}`
	for name, test := range map[string]struct{ want, update string }{
		"nothing configured":    {`{}`, ""},
		"no change":             {`{"includeSCIEnabled":true,"offsetValue":"NONE","replayProtectWindow":0}`, ""},
		"only changed settings": {`{"includeSCIEnabled":true,"replayProtectEnabled":true,"replayProtectWindow":100}`, `{"replayProtectEnabled":true,"replayProtectWindow":100}`},
		"explicit false":        {`{"includeSCIEnabled":false}`, `{"includeSCIEnabled":false}`},
		"offset":                {`{"offsetValue":"IPv6_OFFSET"}`, `{"offsetValue":"IPv6_OFFSET"}`},
	} {
		t.Run(name, func(t *testing.T) {
			update, needed := profileUpdate(settings(current), settings(test.want))
			if needed != (test.update != "") {
				t.Fatalf("needed = %t", needed)
			}
			if got, _ := json.Marshal(update); needed && string(got) != test.update {
				t.Fatalf("update = %s, want %s", got, test.update)
			}
		})
	}
	// The explicit zero of a window must be sent, and id, name and
	// cipherSuite never are.
	update, _ := profileUpdate(settings(`{"replayProtectWindow":100}`), settings(`{"id":2,"name":"other","replayProtectWindow":0}`))
	if got, _ := json.Marshal(update); string(got) != `{"replayProtectWindow":0}` {
		t.Fatalf("update = %s", got)
	}
	planned := gen.MacsecMkaProfileModel{
		Id: types.Int64Value(1), Name: types.StringValue("p1"), CipherSuite: types.StringValue("GCM_AES_256"),
		OffsetValue: types.StringValue("NONE"), IncludeSciEnabled: types.BoolUnknown(), ReplayProtectWindow: types.Int64Null(),
	}
	if got, _ := json.Marshal(plannedProfile(planned)); string(got) != `{"offsetValue":"NONE"}` {
		t.Fatalf("planned settings = %s", got)
	}
}

func TestMacsecPortResourceSchema(t *testing.T) {
	attributes := schemaOf(t, NewMacsecPortResource()).Attributes
	for _, name := range []string{"port", "macsec_type"} {
		attribute, ok := attributes[name].(resourceschema.StringAttribute)
		if !ok || !attribute.Required || len(attribute.PlanModifiers) != 1 || len(attribute.Validators) != 1 {
			t.Fatalf("%s must be a required, validated string that forces a replacement: %+v", name, attribute)
		}
	}
	// macsec_type forces a replacement only when the state has a type.
	replace, ok := attributes["macsec_type"].(resourceschema.StringAttribute)
	if !ok {
		t.Fatal("macsec_type is not a string")
	}
	for state, expected := range map[types.String]bool{types.StringNull(): false, types.StringValue("STATIC"): true} {
		response := planmodifier.StringResponse{PlanValue: types.StringValue("MKA")}
		replace.PlanModifiers[0].PlanModifyString(context.Background(), planmodifier.StringRequest{
			ConfigValue: types.StringValue("MKA"), PlanValue: types.StringValue("MKA"), StateValue: state,
			Plan:  tfsdk.Plan{Raw: tftypes.NewValue(tftypes.String, "plan")},
			State: tfsdk.State{Raw: tftypes.NewValue(tftypes.String, "state")},
		}, &response)
		if response.RequiresReplace != expected {
			t.Errorf("macsec_type with %s in the state: replace = %t, want %t", state, response.RequiresReplace, expected)
		}
	}
	profile, ok := attributes["mka_profile"].(resourceschema.StringAttribute)
	if !ok || len(profile.Validators) != 1 {
		t.Fatal("mka_profile needs exactly one validator")
	}
	for value, valid := range map[string]bool{"": false, "p": true, strings.Repeat("n", 16): true, strings.Repeat("n", 17): false} {
		var response validator.StringResponse
		profile.Validators[0].ValidateString(context.Background(), validator.StringRequest{Path: path.Root("mka_profile"), ConfigValue: types.StringValue(value)}, &response)
		if response.Diagnostics.HasError() == valid {
			t.Errorf("mka_profile %q: valid = %t, want %t", value, !valid, valid)
		}
	}
	for _, name := range []string{"connectivity_association", "mka_profile"} {
		if attribute := attributes[name]; attribute == nil || !attribute.IsOptional() || attribute.IsComputed() {
			t.Errorf("%s must be optional and not computed", name)
		}
	}
	for _, name := range []string{"cipher_suite", "enabled", "encryption_enabled", "offset_value", "mka_enabled", "actor_priority"} {
		if attribute := attributes[name]; attribute == nil || !attribute.IsOptional() || !attribute.IsComputed() {
			t.Errorf("%s must be optional and computed", name)
		}
	}
	// Every attribute except the three shared ones belongs to exactly one type.
	typed := map[string]bool{"port": true, "macsec_type": true, "connectivity_association": true, "cipher_suite": true}
	for _, names := range portTypeSettings {
		for _, name := range names {
			if typed[name] || attributes[name] == nil {
				t.Errorf("%s is listed twice or is not an attribute", name)
			}
			typed[name] = true
		}
	}
	for name := range attributes {
		if !typed[name] {
			t.Errorf("%s belongs to no MACsec type", name)
		}
	}
}

func TestMacsecPortRequests(t *testing.T) {
	unknown := types.BoolUnknown()
	for name, test := range map[string]struct {
		model macsecPortModel
		body  string
	}{
		"static, only the type": {
			macsecPortModel{MacsecType: types.StringValue("STATIC"), Enabled: unknown, EncryptionEnabled: unknown, OffsetValue: types.StringUnknown(), CipherSuite: types.StringUnknown()},
			`{"macsecType":"STATIC"}`,
		},
		"static": {
			macsecPortModel{
				MacsecType: types.StringValue("STATIC"), ConnectivityAssociation: types.StringValue("uplink-ca"), CipherSuite: types.StringValue("GCM_AES_256"),
				Enabled: types.BoolValue(true), EncryptionEnabled: types.BoolValue(false), OffsetValue: types.StringValue("NONE"),
				// Settings of the other type are never sent.
				MkaProfile: types.StringValue("p1"), MkaEnabled: types.BoolValue(true), ActorPriority: types.Int64Value(1),
			},
			`{"macsecType":"STATIC","connectivityAssociation":"uplink-ca","cipherSuite":"GCM_AES_256","enabled":true,"encryptionEnabled":false,"offsetValue":"NONE"}`,
		},
		"mka": {
			macsecPortModel{
				MacsecType: types.StringValue("MKA"), ConnectivityAssociation: types.StringValue("uplink-ca"), MkaProfile: types.StringValue("p1"),
				MkaEnabled: types.BoolValue(true), ActorPriority: types.Int64Value(0), CipherSuite: types.StringUnknown(),
				Enabled: types.BoolValue(true), OffsetValue: types.StringValue("NONE"),
			},
			`{"macsecType":"MKA","connectivityAssociation":"uplink-ca","mkaProfile":"p1","mkaEnabled":true,"actorPriority":0}`,
		},
	} {
		if got, _ := json.Marshal(plannedPort(test.model)); string(got) != test.body {
			t.Errorf("%s: body = %s, want %s", name, got, test.body)
		}
	}
	// What destroy sends: the bodies the measured switch answered with 204.
	for macsecType, body := range map[string]string{
		"STATIC": `{"macsecType":"STATIC","enabled":false}`,
		"MKA":    `{"macsecType":"MKA","mkaEnabled":false}`,
	} {
		if got, _ := json.Marshal(disabledPort(macsecType)); string(got) != body {
			t.Errorf("disabled %s: body = %s, want %s", macsecType, got, body)
		}
	}
}

func TestMacsecPortResponse(t *testing.T) {
	read := func(model macsecPortModel, body string) macsecPortModel {
		var current portSettings
		if err := json.Unmarshal([]byte(body), &current); err != nil {
			t.Fatal(err)
		}
		current.apply(&model)
		return model
	}
	// A port without settings reads as {}: the configured type is kept and
	// its enable flag is false; everything else is null.
	static := read(macsecPortModel{MacsecType: types.StringValue("STATIC"), Enabled: types.BoolValue(true), ConnectivityAssociation: types.StringValue("gone")}, `{}`)
	if static.MacsecType.ValueString() != "STATIC" || static.Enabled != types.BoolValue(false) || !static.ConnectivityAssociation.IsNull() ||
		!static.MkaEnabled.IsNull() || !static.EncryptionEnabled.IsNull() || !static.CipherSuite.IsNull() {
		t.Errorf("STATIC port read as {}: %+v", static)
	}
	mka := read(macsecPortModel{MacsecType: types.StringValue("MKA")}, `{}`)
	if mka.MkaEnabled != types.BoolValue(false) || !mka.Enabled.IsNull() || !mka.ActorPriority.IsNull() {
		t.Errorf("MKA port read as {}: %+v", mka)
	}
	// An imported port without settings has no type and nothing else.
	if imported := read(macsecPortModel{Port: types.StringValue("1:1")}, `{}`); !imported.MacsecType.IsNull() || !imported.Enabled.IsNull() || !imported.MkaEnabled.IsNull() {
		t.Errorf("imported port read as {}: %+v", imported)
	}
	// The device's type replaces the one in the state, an empty reference is
	// none, and settings of the other type are not stored.
	changed := read(macsecPortModel{MacsecType: types.StringValue("STATIC")},
		`{"macsecType":"MKA","connectivityAssociation":"","mkaProfile":"p1","mkaEnabled":true,"actorPriority":16,"cipherSuite":"GCM_AES_128","enabled":true,"offsetValue":"NONE"}`)
	if changed.MacsecType.ValueString() != "MKA" || !changed.ConnectivityAssociation.IsNull() || changed.MkaProfile.ValueString() != "p1" ||
		!changed.MkaEnabled.ValueBool() || changed.ActorPriority.ValueInt64() != 16 || !changed.Enabled.IsNull() || !changed.OffsetValue.IsNull() {
		t.Errorf("port changed to MKA: %+v", changed)
	}
}

func TestMacsecImportIDs(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name     string
		resource resource.ResourceWithImportState
		valid    []string
		invalid  []string
	}{
		{"global", &macsecGlobalSettingsResource{}, []string{"global"}, []string{"", "Global", "1"}},
		{"association", &macsecConnectivityAssociationResource{}, []string{"abcde", strings.Repeat("n", 32)}, []string{"", "abcd", strings.Repeat("n", 33)}},
		{"profile", &macsecMkaProfileResource{}, []string{"1", "512"}, []string{"", "0", "513", "-1", "one", "1 "}},
		{"port", &macsecPortResource{}, []string{"1:5", "1:5:2", "1:mgmt"}, []string{"", "1/5", "port5", "1:5 ", "1:5\n"}},
	} {
		schema := schemaOf(t, test.resource)
		check := func(id string, valid bool) {
			response := resource.ImportStateResponse{State: tfsdk.State{Schema: schema, Raw: tftypes.NewValue(schema.Type().TerraformType(ctx), nil)}}
			test.resource.ImportState(ctx, resource.ImportStateRequest{ID: id}, &response)
			if response.Diagnostics.HasError() == valid {
				t.Errorf("%s: import ID %q: valid = %t, want %t", test.name, id, !valid, valid)
			}
		}
		for _, id := range test.valid {
			check(id, true)
		}
		for _, id := range test.invalid {
			check(id, false)
		}
	}
}
