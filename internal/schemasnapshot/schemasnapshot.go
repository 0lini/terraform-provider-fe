// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

// Package schemasnapshot records the provider's schema (without
// descriptions) as JSON, and lists the changes between two snapshots that
// break existing configurations or state. The snapshot is committed in
// schema/provider.json; CI compares a pull request against the target branch.
package schemasnapshot

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"terraform-provider-fe/internal/provider"
)

// Attribute is what the snapshot keeps of one attribute: what a
// configuration, an output or the state depends on.
type Attribute struct {
	// Type is the Terraform type, or "nested <mode>" for nested attributes.
	Type      string `json:"type"`
	Required  bool   `json:"required,omitempty"`
	Optional  bool   `json:"optional,omitempty"`
	Computed  bool   `json:"computed,omitempty"`
	Sensitive bool   `json:"sensitive,omitempty"`
}

// Snapshot maps a kind ("provider", "resource", "data_source", "action") to
// the type names of that kind, and each to its attributes by dotted path, for
// example "isis.hello_auth.key.value".
type Snapshot map[string]map[string]map[string]Attribute

// Current returns the snapshot of the provider as built.
func Current(ctx context.Context) (Snapshot, error) {
	server, err := providerserver.NewProtocol6WithError(provider.New("snapshot")())()
	if err != nil {
		return nil, err
	}
	response, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		return nil, err
	}
	for _, d := range response.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			return nil, fmt.Errorf("provider schema: %s: %s", d.Summary, d.Detail)
		}
	}
	snapshot := Snapshot{"provider": {"fe": attributes(response.Provider)}, "resource": {}, "data_source": {}, "action": {}}
	for name, schema := range response.ResourceSchemas {
		snapshot["resource"][name] = attributes(schema)
	}
	for name, schema := range response.DataSourceSchemas {
		snapshot["data_source"][name] = attributes(schema)
	}
	for name, schema := range response.ActionSchemas {
		snapshot["action"][name] = attributes(schema.Schema)
	}
	return snapshot, nil
}

func attributes(schema *tfprotov6.Schema) map[string]Attribute {
	result := map[string]Attribute{}
	if schema != nil && schema.Block != nil {
		addAttributes(result, "", schema.Block.Attributes)
	}
	return result
}

func addAttributes(result map[string]Attribute, prefix string, list []*tfprotov6.SchemaAttribute) {
	for _, a := range list {
		entry := Attribute{Required: a.Required, Optional: a.Optional, Computed: a.Computed, Sensitive: a.Sensitive}
		if a.NestedType != nil {
			entry.Type = "nested " + strings.ToLower(a.NestedType.Nesting.String())
			addAttributes(result, prefix+a.Name+".", a.NestedType.Attributes)
		} else {
			entry.Type = a.Type.String()
		}
		result[prefix+a.Name] = entry
	}
}

// Marshal returns the snapshot as indented JSON with sorted keys, so the
// committed file only changes when the schema does.
func (s Snapshot) Marshal() ([]byte, error) {
	out, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// Breaking lists the changes from base to current that break an existing
// configuration, output or state:
//   - a resource, data source, action or attribute is removed;
//   - an attribute changes type;
//   - an attribute becomes required, or a required attribute is added to an
//     object that already existed;
//   - an attribute that could be set becomes read-only;
//   - an attribute becomes sensitive (outputs that use it must then be
//     marked sensitive).
//
// Additions and relaxed rules are not listed. A change that only forces
// replacement (RequiresReplace) is not visible in the schema and not listed.
func Breaking(base, current Snapshot) []string {
	var changes []string
	for _, kind := range slices.Sorted(maps.Keys(base)) {
		for _, name := range slices.Sorted(maps.Keys(base[kind])) {
			now, ok := current[kind][name]
			if !ok {
				changes = append(changes, fmt.Sprintf("%s %s: removed", kind, name))
				continue
			}
			changes = append(changes, breakingAttributes(kind+" "+name, base[kind][name], now)...)
		}
	}
	return changes
}

func breakingAttributes(owner string, base, current map[string]Attribute) []string {
	var changes []string
	removed := map[string]bool{}
	for _, path := range slices.Sorted(maps.Keys(base)) {
		if parentIn(path, removed) {
			continue
		}
		was := base[path]
		now, ok := current[path]
		switch {
		case !ok:
			removed[path] = true
			changes = append(changes, fmt.Sprintf("%s: %s removed", owner, path))
		case now.Type != was.Type:
			changes = append(changes, fmt.Sprintf("%s: %s changed type from %s to %s", owner, path, was.Type, now.Type))
		case now.Required && !was.Required:
			changes = append(changes, fmt.Sprintf("%s: %s became required", owner, path))
		case settable(was) && !settable(now):
			changes = append(changes, fmt.Sprintf("%s: %s became read-only", owner, path))
		case now.Sensitive && !was.Sensitive:
			changes = append(changes, fmt.Sprintf("%s: %s became sensitive", owner, path))
		}
	}
	for _, path := range slices.Sorted(maps.Keys(current)) {
		if _, existed := base[path]; existed || !current[path].Required {
			continue
		}
		// A required attribute inside a new nested object only applies when
		// that object is configured, which no existing configuration does.
		if parent, nested := parentPath(path); !nested || hasPath(base, parent) {
			changes = append(changes, fmt.Sprintf("%s: new required attribute %s", owner, path))
		}
	}
	return changes
}

func settable(a Attribute) bool { return a.Required || a.Optional }

func parentPath(path string) (string, bool) {
	i := strings.LastIndex(path, ".")
	if i < 0 {
		return "", false
	}
	return path[:i], true
}

func hasPath(attributes map[string]Attribute, path string) bool {
	_, ok := attributes[path]
	return ok
}

func parentIn(path string, removed map[string]bool) bool {
	for parent, nested := parentPath(path); nested; parent, nested = parentPath(parent) {
		if removed[parent] {
			return true
		}
	}
	return false
}
