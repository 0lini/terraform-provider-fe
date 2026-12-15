// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package schemasnapshot

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestCommittedSnapshotIsCurrent checks that schema/provider.json matches the
// provider, so a schema change always shows in the pull request. Run
// `make generate` to update it.
func TestCommittedSnapshotIsCurrent(t *testing.T) {
	current, err := Current(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want, err := current.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join("..", "..", "schema", "provider.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatal("schema/provider.json is out of date: run `make generate` and commit it")
	}
}

func TestBreaking(t *testing.T) {
	str := func(extra Attribute) Attribute {
		extra.Type = "tftypes.String"
		return extra
	}
	nested := Attribute{Type: "nested single", Optional: true, Computed: true}
	base := Snapshot{
		"resource": {
			"fe_kept": {
				"id":            str(Attribute{Required: true}),
				"name":          str(Attribute{Optional: true}),
				"count":         {Type: "tftypes.Number", Optional: true},
				"mode":          str(Attribute{Optional: true, Computed: true}),
				"status":        str(Attribute{Computed: true}),
				"key":           str(Attribute{Optional: true}),
				"isis":          nested,
				"isis.metric":   {Type: "tftypes.Number", Optional: true},
				"isis.auth":     nested,
				"isis.auth.key": str(Attribute{Optional: true}),
			},
			"fe_removed": {"id": str(Attribute{Required: true})},
		},
		"action": {"fe_action": {"port": str(Attribute{Required: true})}},
	}
	current := Snapshot{
		"resource": {
			"fe_kept": {
				"id":           str(Attribute{Optional: true, Computed: true}), // relaxed: not breaking
				"name":         str(Attribute{Required: true}),
				"count":        str(Attribute{Optional: true}),
				"mode":         str(Attribute{Computed: true}),
				"status":       str(Attribute{Computed: true, Optional: true}), // relaxed
				"key":          str(Attribute{Optional: true, Sensitive: true}),
				"isis":         nested,
				"isis.metric":  {Type: "tftypes.Number", Optional: true},
				"new_required": str(Attribute{Required: true}),
				"new_optional": str(Attribute{Optional: true}),
				"isis.level":   str(Attribute{Required: true}),
				"lacp":         nested,
				"lacp.key":     str(Attribute{Required: true}), // inside a new object: not breaking
			},
			"fe_new": {"id": str(Attribute{Required: true})},
		},
		"action": {"fe_action": {"port": str(Attribute{Required: true})}},
	}
	want := []string{
		"resource fe_kept: count changed type from tftypes.Number to tftypes.String",
		"resource fe_kept: isis.auth removed", // isis.auth.key is not listed again
		"resource fe_kept: key became sensitive",
		"resource fe_kept: mode became read-only",
		"resource fe_kept: name became required",
		"resource fe_kept: new required attribute isis.level",
		"resource fe_kept: new required attribute new_required",
		"resource fe_removed: removed",
	}
	if got := Breaking(base, current); !slices.Equal(got, want) {
		t.Fatalf("breaking changes:\n got: %q\nwant: %q", got, want)
	}
	if got := Breaking(current, current); len(got) != 0 {
		t.Fatalf("no change must list nothing, got %q", got)
	}
}
