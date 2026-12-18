// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package macsec

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	genMacsec "terraform-provider-fe/internal/provider/macsec/generated/datasource_macsec"
	genPortsState "terraform-provider-fe/internal/provider/macsec/generated/datasource_macsec_ports_state"
)

var _ datasource.DataSourceWithConfigure = (*macsecDataSource)(nil)

// macsecDataSource reads one MACsec endpoint into its generated schema.
type macsecDataSource struct {
	client      *client.Client
	name        string
	description string
	schema      func(context.Context) schema.Schema
	endpoint    string
	// list is the attribute that holds the response when it is an array.
	list string
}

// NewMacsecDataSource constructs the fe_macsec data source.
func NewMacsecDataSource() datasource.DataSource {
	return &macsecDataSource{
		name: "macsec", schema: genMacsec.MacsecDataSourceSchema, endpoint: macsecPath,
		description: "Reads the whole MACsec configuration: the global setting, the connectivity associations, the MKA " +
			"profiles and the settings of every port. The keys of the connectivity associations are left out.\n\n" +
			"Written from the API definition and not tested against a switch with a MACsec license: only the answer of a " +
			"switch without MACsec configuration is known.",
	}
}

// NewMacsecPortsStateDataSource constructs the fe_macsec_ports_state data source.
func NewMacsecPortsStateDataSource() datasource.DataSource {
	return &macsecDataSource{
		name: "macsec_ports_state", schema: genPortsState.MacsecPortsStateDataSourceSchema, endpoint: portsStatePath,
		list: "macsec_ports_state",
		description: "Reads the MACsec state of every port: the status and two packet counters.\n\n" +
			"Written from the API definition and not tested against a switch with a MACsec license: only the answer of a " +
			"switch without MACsec configuration is known, which has no `status`.",
	}
}

func (d *macsecDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + d.name
}

func (d *macsecDataSource) Schema(ctx context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = d.schema(ctx)
	resp.Schema.MarkdownDescription = d.description
	describe(d.name, resp.Schema.Attributes)
}

// attributeDescriptions is keyed by the attribute and the one above it, or the
// data source for a top-level attribute: the OpenAPI describes none of them.
var attributeDescriptions = map[string]string{
	"macsec.enabled":                   "Whether MACsec is enabled on the switch.",
	"macsec.connectivity_associations": "The connectivity associations.",
	"macsec.mka_profiles":              "The MKA profiles.",
	"macsec.ports": "The MACsec settings of every port. A port without MACsec settings has only `port`; " +
		"the settings of the type the port does not use are null.",
	"connectivity_associations.name":        "The name of the connectivity association.",
	"connectivity_associations.key":         "The properties of the pre-shared key that the switch reports. The key itself is never read into the state.",
	"connectivity_associations.ports":       "The ports that use the connectivity association.",
	"key.parity":                            "The transmit key parity: `ODD`, `EVEN` or `NONE`. Null when the switch does not report it.",
	"key.encrypted":                         "Whether the switch reports the key in encrypted form. Null when the switch does not report it.",
	"mka_profiles.id":                       "The ID of the profile.",
	"mka_profiles.name":                     "The name of the profile.",
	"mka_profiles.cipher_suite":             "The cipher suite of the profile: `GCM_AES_128` or `GCM_AES_256`.",
	"mka_profiles.include_sci_enabled":      "Whether the Secure Channel Identifier (SCI) is included in the MACsec tag.",
	"mka_profiles.offset_value":             "The confidentiality offset: `NONE`, `IPv4_OFFSET` or `IPv6_OFFSET`.",
	"mka_profiles.replay_protect_enabled":   "Whether replay protection is enabled.",
	"mka_profiles.replay_protect_window":    "The replay protection window.",
	"mka_profiles.ports":                    "The ports that use the profile.",
	"ports.port":                            "The name of the port, for example `1:5`.",
	"macsec_ports_state.macsec_ports_state": "The MACsec state of every port.",
	"macsec_ports_state.port":               "The name of the port, for example `1:5`.",
	"macsec_ports_state.status": "The MACsec status of the port: `SECURED`, `PENDING`, `UNAUTHENTICATED` or " +
		"`AUTHENTICATED`. Null while MACsec is not active on the port.",
	"macsec_ports_state.rx_sc_ok_pkts":        "The number of received packets that passed the MACsec check (`rxSCOKPkts`).",
	"macsec_ports_state.tx_sc_encrypted_pkts": "The number of packets sent encrypted (`txSCEncryptedPkts`).",
}

func init() {
	for name, description := range portDescriptions {
		attributeDescriptions["ports."+name] = description
	}
}

func describe(parent string, attributes map[string]schema.Attribute) {
	for name, attribute := range attributes {
		description := attributeDescriptions[parent+"."+name]
		switch typed := attribute.(type) {
		case schema.BoolAttribute:
			typed.MarkdownDescription = description
			attributes[name] = typed
		case schema.Int64Attribute:
			typed.MarkdownDescription = description
			attributes[name] = typed
		case schema.StringAttribute:
			typed.MarkdownDescription = description
			attributes[name] = typed
		case schema.ListAttribute:
			typed.MarkdownDescription = description
			attributes[name] = typed
		case schema.SingleNestedAttribute:
			typed.MarkdownDescription = description
			describe(name, typed.Attributes)
			attributes[name] = typed
		case schema.ListNestedAttribute:
			typed.MarkdownDescription = description
			describe(name, typed.NestedObject.Attributes)
			attributes[name] = typed
		case schema.SetNestedAttribute:
			typed.MarkdownDescription = description
			describe(name, typed.NestedObject.Attributes)
			attributes[name] = typed
		}
	}
}

func (d *macsecDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (d *macsecDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configure.Ready(d.client, &resp.Diagnostics) {
		return
	}
	var response any
	if err := d.client.Do(ctx, http.MethodGet, d.endpoint, nil, &response); err != nil {
		resp.Diagnostics.AddError("Error reading fe_"+d.name, err.Error())
		return
	}
	if d.list != "" {
		response = map[string]any{d.list: response}
	}
	value, err := terraformValue(ctx, d.schema(ctx).Type(), response)
	if err != nil {
		resp.Diagnostics.AddError("Error converting the fe_"+d.name+" response", err.Error())
		return
	}
	resp.State.Raw = value
}

// terraformValue converts an API value to a value of schemaType. Attributes
// without a value are null; fields the schema does not have are ignored.
func terraformValue(ctx context.Context, schemaType attr.Type, response any) (tftypes.Value, error) {
	raw, err := json.Marshal(terraformNames(withoutKeyValues(response)))
	if err != nil {
		return tftypes.Value{}, fmt.Errorf("encode response: %w", err)
	}
	value, err := tftypes.ValueFromJSONWithOpts(raw, schemaType.TerraformType(ctx), tftypes.ValueFromJSONOpts{IgnoreUndefinedAttributes: true})
	if err != nil {
		return tftypes.Value{}, fmt.Errorf("decode response: %w", err)
	}
	return value, nil
}

// withoutKeyValues removes the value of every pre-shared key. The schema has
// no attribute for it, so it would be ignored anyway; removing it here keeps
// a key out of the state even if a later schema gains a "value" attribute.
func withoutKeyValues(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		if key, ok := typed["key"].(map[string]any); ok {
			delete(key, "value")
		}
		for _, item := range typed {
			withoutKeyValues(item)
		}
	case []any:
		for _, item := range typed {
			withoutKeyValues(item)
		}
	}
	return value
}

// irregularNames are the API names the generator's snake_case conversion
// would split in the wrong place, or not at all.
var irregularNames = map[string]string{
	"includeSCIEnabled": "include_sci_enabled",
	"rxSCOKPkts":        "rx_sc_ok_pkts",
	"txSCEncryptedPkts": "tx_sc_encrypted_pkts",
}

// terraformNames converts the camelCase keys of an API value to snake_case.
func terraformNames(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(typed))
		for key, item := range typed {
			name, irregular := irregularNames[key]
			if !irregular {
				var converted strings.Builder
				for _, character := range key {
					if unicode.IsUpper(character) {
						converted.WriteByte('_')
					}
					converted.WriteRune(unicode.ToLower(character))
				}
				name = converted.String()
			}
			result[name] = terraformNames(item)
		}
		return result
	case []any:
		result := make([]any, len(typed))
		for index, item := range typed {
			result[index] = terraformNames(item)
		}
		return result
	default:
		return value
	}
}
