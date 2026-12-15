// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"errors"
	"strings"
	"testing"
)

// A refusal names the check that failed and still matches ErrRoute.
func TestBalancerRefusalsNameTheirCause(t *testing.T) {
	b, err := NewBalancer(100)
	if err != nil {
		t.Fatal(err)
	}
	err = b.Update(Backend{ID: "a", Generation: 3, Weight: 1, Capacity: 4})
	if err != nil {
		t.Fatal(err)
	}
	err = b.Update(Backend{ID: "a", Generation: 3, Weight: 1, Capacity: 5})
	if !errors.Is(err, ErrRoute) || !strings.Contains(err.Error(), `backend "a"`) || !strings.Contains(err.Error(), "capacity 4") {
		t.Fatalf("capacity change: %v", err)
	}
	err = b.Remove("a", 3)
	if !errors.Is(err, ErrRoute) || !strings.Contains(err.Error(), "still has requests in flight") {
		t.Fatalf("remove while serving: %v", err)
	}
	err = Balance{Retry: 9}.Validate()
	if !errors.Is(err, ErrRoute) || !strings.Contains(err.Error(), "retry 9") {
		t.Fatalf("retry: %v", err)
	}
}
