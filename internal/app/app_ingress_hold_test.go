// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/logsub/logtest"
)

// One listener's permit mismatch holds that listener only: the next one
// still runs and reports its floor, the failure comes back once, and the
// reason is logged once however many passes repeat it.
func TestOneListenersFailureDoesNotEndThePass(t *testing.T) {
	log := logtest.Start(t)
	bad := errors.New("ingress a: the permit does not match")
	var ran []string
	step := func(key string) (uint64, error) {
		ran = append(ran, key)
		if key == "a" {
			return 0, bad
		}
		return 7, nil
	}
	var floor uint64
	var err error
	for range 3 {
		ran = nil
		floor, err = holdEachIngressKey([]string{"a", "b"}, step)
		if len(ran) != 2 || ran[1] != "b" {
			t.Fatalf("the listener after the failing one did not run: %v", ran)
		}
	}
	if floor != 7 || !errors.Is(err, bad) {
		t.Fatalf("floor %d, error %v", floor, err)
	}
	log.Once("held: ingress a: the permit does not match")
	// A different reason for the same key logs again.
	_, _ = holdEachIngressKey([]string{"a"}, func(string) (uint64, error) { return 0, errors.New("another reason") })
	log.Once("another reason")
}
