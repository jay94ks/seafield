// SPDX-License-Identifier: Apache-2.0

package server

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

// An order whose account key could not be borrowed says why: the borrow
// key is not set up, or sfcd refused the loan; anything else stays account.
func TestACMEAccountFailureCodes(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("account le: %w", errBorrowMissing), "borrow-key-missing"},
		{fmt.Errorf("account le: %w", errAutomationMissing), "borrow-key-missing"},
		{fmt.Errorf("account le: %w", &sfc.Error{Code: sfc.CodeDenied}), "borrow-denied"},
		{fmt.Errorf("account le: %w", errProviderMissing), "account"},
		{errors.New("ca down"), "account"},
	} {
		if got := acmeAccountFailure(c.err); got != c.want {
			t.Errorf("%v: %s, want %s", c.err, got, c.want)
		}
	}
}
