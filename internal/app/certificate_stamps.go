// SPDX-License-Identifier: Apache-2.0

package app

import (
	"sync"

	"github.com/jay94ks/seafield/internal/ingress"
)

// certStamp is what one successful certificate load of a host saw: the
// committed state it read (the applied index), the certificates it returned,
// and until when the clock alone cannot change the answer.
type certStamp struct {
	index   uint64
	until   int64
	digests [][32]byte
}

// certStamps lets a recheck of a host whose answer cannot have changed cost
// nothing. The verdicts a load reads are all committed state (the certificate
// book, the ingress tree and its gateways, the members, the features), so an
// unchanged applied index means unchanged verdicts; the clock matters only at
// a certificate's validity boundary, which the stamp carries as until. A
// renewal, a revoke, a removed domain, a lost permit or a withdrawn member is
// a committed change: it moves the index and the next recheck loads in full.
type certStamps struct {
	mu sync.Mutex
	m  map[string]certStamp
}

const certStampLimit = 1024

// fresh reports whether the load of host that produced previous is still the
// answer at the applied index and time at.
func (c *certStamps) fresh(host string, index uint64, at int64, previous []ingress.CertificateVersion) bool {
	if len(previous) == 0 {
		return false
	}
	c.mu.Lock()
	stamp, ok := c.m[host]
	c.mu.Unlock()
	if !ok || stamp.index != index || at >= stamp.until || len(stamp.digests) != len(previous) {
		return false
	}
	for i, p := range previous {
		if p.Digest != stamp.digests[i] || p.Certificate.PrivateKey == nil || at >= p.NotAfter {
			return false
		}
	}
	return true
}

// record keeps what a load of host that succeeded saw.
func (c *certStamps) record(host string, index uint64, until int64, result []ingress.CertificateVersion) {
	digests := make([][32]byte, 0, len(result))
	for _, v := range result {
		digests = append(digests, v.Digest)
		if until == 0 || v.NotAfter < until {
			until = v.NotAfter
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]certStamp{}
	}
	if _, ok := c.m[host]; !ok && len(c.m) >= certStampLimit {
		for k := range c.m { // a full book drops any one: only cost changes
			delete(c.m, k)
			break
		}
	}
	c.m[host] = certStamp{index: index, until: until, digests: digests}
}

// forget drops the stamp of host (its load failed or its answer went).
func (c *certStamps) forget(host string) {
	c.mu.Lock()
	delete(c.m, host)
	c.mu.Unlock()
}
