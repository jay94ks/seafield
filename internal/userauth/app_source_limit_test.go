// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/sfcp"
)

type closedInput struct{ sfcp.Stream }

var errInputRead = errors.New("input read")

func (closedInput) Read([]byte) (int, error) { return 0, errInputRead }

// A plan input with uploaded scripts has its own bound, above the app
// document's: it is read, not refused for its size.
func TestPlanInputWithScriptsIsRead(t *testing.T) {
	_, err := readUserInput(nil, closedInput{}, 1, [32]byte{1}, 1024, [32]byte{2}, appSourceInputMaxBytes)
	if errors.Is(err, sfcp.ErrBudget) || err == nil {
		t.Fatal(err)
	}
}
