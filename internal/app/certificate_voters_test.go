// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress"
)

// A key read that finds no voter to ask says so, with its own error, so that
// ingress tries again instead of treating the certificate as bad; the text
// names what happened.
func TestAskVotersWithNoVoterSaysNoVoterAnswered(t *testing.T) {
	_, err := (&Runtime{}).askPeers(context.Background(), nil, nil, [32]byte{})
	if !errors.Is(err, ingress.ErrNoVoterReachable) {
		t.Fatalf("no voter connected: %v", err)
	}
	if !strings.Contains(err.Error(), "no voter answered") || strings.Contains(err.Error(), "identity or purpose denied") {
		t.Fatalf("the text sends the reader the wrong way: %q", err)
	}
}
