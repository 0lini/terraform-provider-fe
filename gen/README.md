# Fabric Engine Provider Code & Documentation Generation

## Prerequisites

Install both HashiCorp code-generation tools:

```bash
go install github.com/hashicorp/terraform-plugin-codegen-openapi/cmd/tfplugingen-openapi@latest
go install github.com/hashicorp/terraform-plugin-codegen-framework/cmd/tfplugingen-framework@latest
```

### Tools:

tfplugingen-openapi module. (last used: v0.3.0)

tfplugingen-framework module. (last used: v0.4.1)

## 1. Establish the API Contract

Since this terraform project needs to work with VOSS versions v9.3.1 and beyond, keep a OpenApi yaml file inside this folder thats newer than v9.3.1.

Before generating, record the resource/data-source names, paths and HTTP methods, identity/import format, response shapes, and delete semantics. 

## 2. Configure the OpenAPI Generator

Create or update `<use_case>_generator_config.yml`. Each entry selects API operations and defines the Terraform name; schema aliases can map API path parameters to Terraform attributes:

Example: 

```yaml
provider:
	name: fe

resources:
	ethernet_interface:
		create:
			path: /v0/configuration/ports/{port}
			method: PATCH
		read:
			path: /v0/configuration/ports/{port}
			method: GET
		update:
			path: /v0/configuration/ports/{port}
			method: PATCH
		schema:
			attributes:
				aliases:
					port: id

data_sources:
	ethernet_interface:
		read:
			path: /v0/configuration/ports/{port}
			method: GET
		schema:
			attributes:
				aliases:
					port: id
```


## 3. Generate the Provider Code Specification

`tfplugin-openapi` converts the OpenAPI yaml specification file plus the generator config file into an intermediate JSON provider code specification:

```bash
USE_CASE=ethernet

tfplugingen-openapi generate \
	--config "./${USE_CASE}_generator_config.yml" \
	--output "./${USE_CASE}_provider_spec.json" \
	./fabric-engine-openapi_9.4.1.yaml
```

Inspect warnings and verify that every selected resource/data source has a non-empty schema with the expected names, aliases, nested types, attribute modes, and validators.

### Unsupported `allOf` Schemas

If generation fails, skips an object, or emits an empty schema because of unsupported `allOf`, create a versioned modified input, leaving the original untouched:

```bash
cp fabric-engine-openapi_9.4.1.yaml fabric-engine-openapi_9.4.1_modified.yaml
```

In that copy, resolve local references and flatten only the compositions required by the selected operations, including nested array items. Merge properties and required lists while preserving constraints, descriptions, formats, enums, and other metadata. Do not silently resolve conflicting properties or change discriminator/polymorphic semantics. 

Validate the YAML, then rerun `tfplugin-openapi` with the modified file as its final argument. Retain the modified input here so regeneration remains auditable.

### MACsec

`macsec_generator_config.yml` needs a modified input and two edits of the intermediate specification. MACsec was written from the OpenAPI definition without a switch that has a MACsec license; see the package comment of `internal/provider/macsec`.

Edits in the modified OpenAPI input (`components.schemas` unless a path is named):

1. `MacsecMKAProfileUpdate_replayProtectWindow` is an `anyOf` of two integer ranges (0, or 5-500); `tfplugingen-openapi` reports `unsupported multi-type` and skips the attribute. Replace the component with a single integer:

   ```yaml
       MacsecMKAProfileUpdate_replayProtectWindow:
         default: 0
         maximum: 500
         minimum: 0
         type: integer
         title: MacsecMKAProfileUpdate_replayProtectWindow
   ```

   The generated validator then accepts 1-4, which the device rejects. Enforce "0 or 5-500" in the handwritten `macsec_mka_profile` resource.
2. `MacsecMKAProfileCreate`, `MacsecMKAProfileAllSettings` and `MacsecStatePerPort` are `allOf` compositions: resolve the references and merge the `properties` and `required` lists into one object each, as described above.
3. `MacsecPortSettings` (the entries of `ports` in `MacsecAllConfig`) is an `anyOf` of `MacsecMKASettingsPerPort` and `StaticMacsecSettingsPerPort` with the discriminator `macsecType`. Replace it with one object that has `port`, `macsecType` and the properties of both shapes, without their defaults:

   ```yaml
       MacsecPortSettings:
         title: MacsecPortSettings
         type: object
         properties:
           port: {...}                     # unchanged
           macsecType: {...}               # unchanged
           actorPriority: {...}            # from MacsecMKASettingsPerPort
           cipherSuite: {...}              # in both shapes
           connectivityAssociation: {...}  # in both shapes
           mkaEnabled: {...}               # from MacsecMKASettingsPerPort
           mkaProfile: {...}               # from MacsecMKASettingsPerPort
           enabled: {...}                  # from StaticMacsecSettingsPerPort
           encryptionEnabled: {...}        # from StaticMacsecSettingsPerPort
           offsetValue: {...}              # from StaticMacsecSettingsPerPort
   ```

   This changes the polymorphic schema into a flat one, which is only acceptable because nothing but the read-only `macsec` data source uses it: a port has the attributes of its own type and null for the others.
4. `MacsecAllConfig` is an `allOf` of `MacsecGlobalSettings` and `MacsecAllConfig_allOf`: merge it after the edits above.
5. `paths./v0/state/macsec/ports.get.parameters`: remove the optional query parameter `port`. It would become a top-level attribute `port` of the `macsec_ports_state` data source next to the `port` of the list entries, and the filter is not used.

`macsec_port` is not generated. Its request body (`MacsecSettingsPerPort`) is the same `anyOf` with discriminator, and a resource needs the two shapes kept apart: the schema and model are handwritten in `internal/provider/macsec/macsec_port_resource.go`, which validates that settings of the other type are not set.

Edits in `macsec_provider_spec.json`, between `tfplugingen-openapi` and `tfplugingen-framework`. The generator splits attribute names at lower-to-upper case changes only, which makes three names unreadable:

```bash
sed -i 's/"include_scienabled"/"include_sci_enabled"/; s/"rx_scokpkts"/"rx_sc_ok_pkts"/; s/"tx_scencrypted_pkts"/"tx_sc_encrypted_pkts"/' macsec_provider_spec.json
```

The handwritten code maps these three names back to `includeSCIEnabled`, `rxSCOKPkts` and `txSCEncryptedPkts`.

After copying the packages, remove the four schema defaults from `generated/resource_macsec_mka_profile/` (section 6). The handwritten resources also change what the generator cannot know from the OpenAPI: in `macsec_connectivity_association` the name length is 5-32 (the create schema says 1-32, the device refuses fewer than 5), `key.value` is sensitive, and `key.parity` and `key.encrypted` are not computed; in `macsec_mka_profile`, `cipher_suite` is read-only (the device refuses it in a request although the create and update schemas list it).

## 4. Generate Framework Schemas and Models

`tfplugin-framework` reads the exact JSON file produced and reviewed above and generates files which contain schemas for the objects defined in the generator config:

```bash
tfplugingen-framework generate all \
	--input "./${USE_CASE}_provider_spec.json" \
	--output ./internal/provider \
	--package provider_fe
```

Inspect the emitted `resource_<name>/` and `datasource_<name>/` packages. Copy only the packages for this use case into `../internal/provider/<use_case>/generated/`, preserving their generated headers. Do not copy generated provider wiring over `../internal/provider/provider.go`. Apply and verify any remaining manual schema corrections after installation.

## 5. Scaffold Handwritten Behavior

Scaffolding creates the starting implementation structure; it is separate from schema/model generation. 

```bash
RESOURCE_NAME = ethernet_interface

tfplugingen-framework scaffold resource \
	--name ${RESOURCE_NAME} \
	--force \
	--output-dir internal/provider

DATASOURCE_NAME = ethernet_data_sources

tfplugingen-framework scaffold data-source \
	--name ${DATASOURCE_NAME} \
	--force \
	--output-dir internal/provider

```

Use `--force` only after verifying that the destination contains disposable output. Never rerun it over an existing permanent implementation. Repeat resource scaffolding for each new resource.

Move only the implementation scaffolds into `../internal/provider/<use_case>/` and adapt the Go package. Delegate `Schema` to the installed generated schema function.

Implement metadata, client configuration, CRUD/read operations, request/response conversion, diagnostics, and import where supported. Use the shared client, escape path identifiers, preserve explicit false/zero values, refresh state after writes, and implement the agreed delete semantics. Register each constructor manually in the permanent provider's `provider.go`.

## 6. Required Manual Changes

Reapply this checklist after every regeneration.


### CHANGES REQUIRED FOR FILES INSIDE "{use_case}/generated/"

#### Schema defaults: Delete the default values of the attributes in the schemas from the generated resource/data-source .go files, including nested attributes. Removing schema defaults prevents Terraform from automatically planning unwanted values.


Record any further required changes here so another developer can repeat them after regeneration. Include the affected file/attribute, exact edit, reason.

## Documentation generation

Update examples and regenerate provider documentation using the repository's documentation target (`make generate`). Review the resulting arguments, computed fields, names, and import instructions. Generation is complete only when schemas, resource and data-source scaffolds and applicable documentation are in place.
