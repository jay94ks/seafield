// SPDX-License-Identifier: Apache-2.0

package certstore

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
)

// Why a certificate Raft ordered ahead was not served.
const (
	SkipNotLoaded = "not-loaded"    // this node holds no body of it yet
	SkipExpired   = "expired"       // the body is past NotAfter
	SkipNotYet    = "not-yet-valid" // the body is before NotBefore
	// A body that is held but does not verify is skipped with the reason
	// Verify refused it for (RefuseSigner, RefuseSig, ...).
)

// Pick is one certificate to serve a host with.
type Pick struct {
	Record CertRecord
	Body   CertBody
}

// Skip is a certificate that Raft ordered ahead of something that serves, and
// the reason it does not serve itself.
type Skip struct {
	ID     CertID
	Reason string
}

// Plan is what a node serves a host with, and what it passed over.
type Plan struct {
	// Picks has at most one certificate per family, ECDSA first.
	Picks []Pick
	// Skipped lists, in Raft order, the certificates ordered ahead of a pick of
	// the same family that did not serve. A caller logs it once when it
	// appears and once when it clears. A certificate nothing else stands in
	// for is not listed: nothing was served in its place.
	Skipped []Skip
	// Until is the first time (unix seconds) the plan can change by time alone:
	// a pick's NotAfter or a body's NotBefore. 0 when time changes nothing.
	Until int64
}

// Loader is the plain way to load a body for Serving: the body this node holds
// (body), checked against its record with trusted. A node that serves many
// handshakes caches the verdict per record and body version instead.
func Loader(body func(CertID) (CertBody, bool), trusted func(signer [32]byte) bool) func(CertRecord) (CertBody, string) {
	return func(r CertRecord) (CertBody, string) {
		b, ok := body(r.ID)
		if !ok {
			return CertBody{}, SkipNotLoaded
		}
		if err := b.Verify(r, trusted); err != nil {
			return CertBody{}, RefusalReason(err)
		}
		return b, ""
	}
}

// RefusalReason is the reason a Verify or Put error carries.
func RefusalReason(err error) string {
	var refusal *Refusal
	if errors.As(err, &refusal) {
		return refusal.Reason
	}
	return RefuseInvalid
}

// Serving decides which certificates serve host. Raft's order decides who
// wins: among the records that name the host, an exact name before a wildcard,
// then the most recently created, then the lower id. Whether a record serves
// is this node's own fact: it needs a body verified against a trusted signer
// that is valid at `at`.
// While the newest is not loaded yet or is past NotAfter, the next one in
// Raft order serves in its place. load gives each candidate's verified body or
// the reason it cannot serve ("" when it can); it is called once per
// candidate, so a caller that caches verdicts does no signature work here.
func Serving(records []CertRecord, host string, load func(CertRecord) (CertBody, string), at int64) Plan {
	type candidate struct {
		r     CertRecord
		score int
	}
	var cands []candidate
	for _, r := range records {
		if r.Disabled() || r.Validate() != nil {
			continue
		}
		if best := r.score(host); best > 0 {
			cands = append(cands, candidate{r, best})
		}
	}
	slices.SortFunc(cands, func(a, b candidate) int {
		if a.score != b.score {
			return b.score - a.score
		}
		if a.r.CreatedRevision != b.r.CreatedRevision {
			if a.r.CreatedRevision > b.r.CreatedRevision {
				return -1
			}
			return 1
		}
		switch {
		case a.r.ID < b.r.ID:
			return -1
		case a.r.ID > b.r.ID:
			return 1
		}
		return 0
	})
	var plan Plan
	picked := map[string]bool{}
	var passed []Skip
	passedFamily := map[CertID]string{}
	for _, c := range cands {
		b, why := load(c.r)
		if why != "" {
			passed = append(passed, Skip{ID: c.r.ID, Reason: why})
			continue
		}
		m := b.Certificate.Metadata
		family := Family(m.Algorithm)
		switch {
		case at < m.NotBefore:
			passed = append(passed, Skip{ID: c.r.ID, Reason: SkipNotYet})
			passedFamily[c.r.ID] = family
			plan.Until = soonest(plan.Until, m.NotBefore)
			continue
		case at >= m.NotAfter:
			passed = append(passed, Skip{ID: c.r.ID, Reason: SkipExpired})
			passedFamily[c.r.ID] = family
			continue
		}
		plan.Until = soonest(plan.Until, m.NotAfter)
		if picked[family] {
			continue
		}
		picked[family] = true
		plan.Picks = append(plan.Picks, Pick{Record: c.r, Body: b})
	}
	slices.SortStableFunc(plan.Picks, func(a, b Pick) int {
		return strings.Compare(Family(a.Body.Certificate.Metadata.Algorithm), Family(b.Body.Certificate.Metadata.Algorithm)) // "ecdsa" before "rsa"
	})
	// A skipped certificate is a fallback only when something older serves in
	// its place. A body that is not loaded has no known family, so it counts
	// when any pick exists; an expired one counts when its own family has one.
	for _, s := range passed {
		if len(plan.Picks) == 0 {
			continue
		}
		if f, known := passedFamily[s.ID]; known && !picked[f] {
			continue
		}
		plan.Skipped = append(plan.Skipped, s)
	}
	return plan
}

func soonest(a, b int64) int64 {
	if a == 0 || b < a {
		return b
	}
	return a
}

// score is how well the record's names fit host: 0 none, higher is closer
// (an exact name beats a wildcard).
func (r CertRecord) score(host string) int {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	ip := false
	if a, err := netip.ParseAddr(host); err == nil {
		host, ip = a.Unmap().String(), true
	}
	best := 0
	for _, name := range r.Names {
		s := MatchHost(name, host)
		if s == 1 && (ip || strings.HasPrefix(host, "*.")) {
			s = 0
		}
		best = max(best, s)
	}
	return best
}

// Covers says whether one of the record's names answers host.
func (r CertRecord) Covers(host string) bool { return r.score(host) > 0 }
