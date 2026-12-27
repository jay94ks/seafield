// SPDX-License-Identifier: Apache-2.0

package control

import (
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// Reading the catalog again while the certificate book and the ingress tree
// are the stored bytes it came from costs no decode; every committed change a
// gateway's verdict reads (a renewal, a revoke, a removed domain) shows at the
// next read.
func TestCertificatesSharedDecodesOnlyWhenTheBookChanges(t *testing.T) {
	f := newNodeStorageFixture(t)
	treeDomain(t, f, "shop.example", "")
	v := controlCertificate(t, f, 1, fmt.Sprintf("user-%d", f.next+1))
	f.apply("admin", "put-certificate", 0, CertificatePut{v}, state.Applied)
	before := CertificateCatalogDecodes()
	first, err := f.p.CertificatesShared(f.s)
	if err != nil || len(first.LookupHost("shop.example", 3)) != 1 {
		t.Fatal("the linked certificate is missing", err)
	}
	afterFirst := CertificateCatalogDecodes()
	if afterFirst-before > 1 {
		t.Fatalf("the first read decoded %d times", afterFirst-before)
	}
	for i := 0; i < 50; i++ {
		c, err := f.p.CertificatesShared(f.s)
		if err != nil || len(c.LookupHost("shop.example", 3)) != 1 {
			t.Fatal("an unchanged read changed", err)
		}
	}
	if CertificateCatalogDecodes() != afterFirst {
		t.Fatalf("50 unchanged reads decoded %d more times", CertificateCatalogDecodes()-afterFirst)
	}
	// A renewal: a newer certificate takes the link at the next read.
	newer := controlCertificate(t, f, 2, fmt.Sprintf("user-%d", f.next+1))
	f.apply("admin", "put-certificate", 0, CertificatePut{newer}, state.Applied)
	c, _ := f.p.CertificatesShared(f.s)
	if got := c.LookupHost("shop.example", 3); len(got) != 1 || got[0].Metadata.ID != newer.Metadata.ID {
		t.Fatal("a renewal was not seen at the next read")
	}
	// A revoke: the disabled certificate no longer links.
	f.apply("admin", "disable-certificate", 0, CertificateSelection{ID: newer.Metadata.ID}, state.Applied)
	c, _ = f.p.CertificatesShared(f.s)
	if got := c.LookupHost("shop.example", 3); len(got) != 1 || got[0].Metadata.ID != v.Metadata.ID {
		t.Fatal("a revoke was not seen at the next read")
	}
	// A removed domain: nothing links for its names.
	book, _ := f.p.IngressTree(f.s)
	f.apply("admin", IngressTreeChangeAction, book.Roots[IngressClusterScope], IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{ingressOp(t, tree.OpDomainRemove, "shop.example", nil)}}, state.Applied)
	c, _ = f.p.CertificatesShared(f.s)
	if len(c.LookupHost("shop.example", 3)) != 0 || slices.Contains(c.Domains(), "shop.example") {
		t.Fatal("a removed domain was not seen at the next read")
	}
}

// The validity boundary is the next time the clock alone changes a link.
func TestCatalogNextBoundary(t *testing.T) {
	f := newNodeStorageFixture(t)
	treeDomain(t, f, "shop.example", "")
	v := controlCertificate(t, f, 1, fmt.Sprintf("user-%d", f.next+1))
	f.apply("admin", "put-certificate", 0, CertificatePut{v}, state.Applied)
	c, _ := f.p.Certificates(f.s)
	if got := c.NextBoundary(0); got != 1 {
		t.Fatalf("the first boundary is %d, want the start 1", got)
	}
	if got := c.NextBoundary(1); got != v.Metadata.NotAfter {
		t.Fatalf("the next boundary is %d, want the end %d", got, v.Metadata.NotAfter)
	}
	if got := c.NextBoundary(v.Metadata.NotAfter); got != 0 {
		t.Fatalf("no boundary should follow the end, got %d", got)
	}
}

// The catalog and the tree view are shared between handshakes: many readers
// at once, none of which may write. Run under -race.
func TestSharedCertificateReadersOnlyRead(t *testing.T) {
	f := newNodeStorageFixture(t)
	treeDomain(t, f, "shop.example", "")
	v := controlCertificate(t, f, 1, fmt.Sprintf("user-%d", f.next+1))
	f.apply("admin", "put-certificate", 0, CertificatePut{v}, state.Applied)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				c, err := f.p.CertificatesShared(f.s)
				if err != nil {
					t.Error(err)
					return
				}
				_ = c.LookupHost("shop.example", 3)
				_ = c.Serves("shop.example", v.Metadata.ID, 3)
				_ = c.Domains()
				view, err := f.p.ingressTreeViewShared(f.s)
				if err != nil {
					t.Error(err)
					return
				}
				_ = view.CertificateHolder("shop.example", "node", nil)
				_ = view.CertificateHolderDomain("shop.example", "node", nil)
			}
		}()
	}
	wg.Wait()
}
