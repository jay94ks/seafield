// SPDX-License-Identifier: Apache-2.0

package control

import (
	"net/netip"
	"testing"

	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/network/services"
)

// While a surged original still holds its address, every name of its
// successor also names the original's generation; nothing else is added.
func TestSurgeServingNamesAddsTheHeldOriginal(t *testing.T) {
	const task = "workload/task/tenant/app/web/node-a/r1/lan/0"
	b, _ := network.NewBook(8)
	b, err := b.AddPool(network.Pool{ID: "p", Network: "n", Owner: "o", Prefix: netip.MustParsePrefix("10.1.0.0/24"), Gateway: netip.MustParseAddr("10.1.0.1"), MTU: 1500})
	if err != nil {
		t.Fatal(err)
	}
	b, _, err = b.Reserve(task, "o", "n", "", 3, netip.Addr{})
	if err != nil {
		t.Fatal(err)
	}
	b, _, err = b.Reserve(task, "o", "n", "", 5, netip.Addr{})
	if err != nil {
		t.Fatal(err)
	}
	a, err := services.NewAuthority([32]byte{1}, b)
	if err != nil {
		t.Fatal(err)
	}
	names := []services.DNSName{{Name: "web.app", Endpoint: task, Generation: 5}, {Name: "alias", Endpoint: task, Generation: 5}, {Name: "legacy", Endpoint: "other/0", Generation: 5}}
	got := surgeServingNames(a, names)
	want := append(append([]services.DNSName(nil), names...), services.DNSName{Name: "web.app", Endpoint: task, Generation: 3}, services.DNSName{Name: "alias", Endpoint: task, Generation: 3})
	if len(got) != len(want) {
		t.Fatal("original generation not served beside its successor", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatal("unexpected serving names", got)
		}
	}
	if &got[0] == &names[0] {
		t.Fatal("committed names were modified in place")
	}
	if again := surgeServingNames(a, names[:1:1]); len(again) != 2 {
		t.Fatal(again)
	}
	original := []services.DNSName{{Name: "web.app", Endpoint: task, Generation: 3}}
	if got := surgeServingNames(a, original); len(got) != 1 {
		t.Fatal("an original named its uncommitted successor", got)
	}
}
