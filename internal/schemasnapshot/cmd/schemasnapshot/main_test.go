// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"terraform-provider-fe/internal/schemasnapshot"
)

// TestRunSameFileForOutputAndBase checks that -o and -base may name the same
// file: the old snapshot is compared before the new one replaces it.
func TestRunSameFileForOutputAndBase(t *testing.T) {
	current, err := schemasnapshot.Current(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The base has an attribute the provider no longer has: a breaking change.
	current["resource"]["fe_lag"]["removed_attribute"] = schemasnapshot.Attribute{Type: "tftypes.String", Optional: true}
	old, err := current.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "provider.json")
	if err := os.WriteFile(file, old, 0o600); err != nil {
		t.Fatal(err)
	}

	breaking, err := run(file, file)
	if err != nil {
		t.Fatal(err)
	}
	if !breaking {
		t.Fatal("the base was overwritten before it was compared: no breaking change reported")
	}
	written, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(written) == string(old) {
		t.Fatal("the output was not written")
	}
}
