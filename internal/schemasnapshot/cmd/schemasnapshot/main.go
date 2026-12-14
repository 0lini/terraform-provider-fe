// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

// Command schemasnapshot writes the provider's schema snapshot, or lists the
// breaking changes since a base snapshot.
//
//	go run ./internal/schemasnapshot/cmd/schemasnapshot -o schema/provider.json
//	go run ./internal/schemasnapshot/cmd/schemasnapshot -base base.json
//
// With -base it exits with status 1 when there are breaking changes.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"terraform-provider-fe/internal/schemasnapshot"
)

func main() {
	output := flag.String("o", "", "write the current snapshot to this file")
	base := flag.String("base", "", "list the breaking changes since this snapshot")
	flag.Parse()
	breaking, err := run(*output, *base)
	if err != nil {
		fmt.Fprintln(os.Stderr, "schemasnapshot:", err)
		os.Exit(2)
	}
	if breaking {
		os.Exit(1)
	}
}

// run writes the snapshot to output and reports whether the schema has
// breaking changes since the snapshot in base (when given). The base is read
// before the output is written, so both may name the same file.
func run(output, base string) (bool, error) {
	current, err := schemasnapshot.Current(context.Background())
	if err != nil {
		return false, err
	}
	var previous schemasnapshot.Snapshot
	if base != "" {
		raw, err := os.ReadFile(base)
		if err != nil {
			return false, err
		}
		if err := json.Unmarshal(raw, &previous); err != nil {
			return false, fmt.Errorf("%s: %w", base, err)
		}
	}
	if output != "" {
		out, err := current.Marshal()
		if err != nil {
			return false, err
		}
		if err := os.WriteFile(output, out, 0o644); err != nil { //nolint:gosec // a committed, non-secret file.
			return false, err
		}
	}
	if base == "" {
		return false, nil
	}
	changes := schemasnapshot.Breaking(previous, current)
	if len(changes) == 0 {
		fmt.Println("No breaking schema changes.")
		return false, nil
	}
	fmt.Printf("%d breaking schema change(s):\n", len(changes))
	for _, change := range changes {
		fmt.Println("  -", change)
	}
	return true, nil
}
