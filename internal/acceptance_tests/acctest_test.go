// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package acctest

import (
	"os"
	"testing"
)

// TestPreCheckClearsEveryFEVariable checks that PreCheck clears FE_*
// variables it has no list of, including ones a future setting would add.
func TestPreCheckClearsEveryFEVariable(t *testing.T) {
	t.Setenv("FE_TOKEN_TTL", "600")
	t.Setenv("FE_SOME_FUTURE_SETTING", "x")
	t.Setenv("TF_LOG_FE_TEST", "kept")
	t.Run("PreCheck", func(t *testing.T) {
		t.Setenv("TF_ACC", "1")
		PreCheck(t)
		for _, name := range []string{"FE_TOKEN_TTL", "FE_SOME_FUTURE_SETTING"} {
			if value := os.Getenv(name); value != "" {
				t.Errorf("%s = %q after PreCheck, want empty", name, value)
			}
		}
		if os.Getenv("TF_LOG_FE_TEST") != "kept" {
			t.Error("PreCheck cleared a variable without the FE_ prefix")
		}
	})
}
