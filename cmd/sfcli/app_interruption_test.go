// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
)

// Every interruption code the planner writes has its own text in app diff.
func TestInterruptionTextNamesEveryCode(t *testing.T) {
	if interruptionText("") != "" {
		t.Fatal("no interruption must stay empty")
	}
	seen := map[string]bool{}
	for _, code := range deployment.InterruptionCodes {
		text := interruptionText(code)
		if !strings.HasPrefix(text, "stops: ") || !strings.HasSuffix(text, "("+code+")") || seen[text] {
			t.Error(code, text)
		}
		seen[text] = true
	}
}
