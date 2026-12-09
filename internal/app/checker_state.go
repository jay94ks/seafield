// SPDX-License-Identifier: Apache-2.0

package app

import (
	"sync"
	"time"

	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

// checkerState is the lifecycle checker part of the Runtime (R18 S7):
// source cache, run state and the observation size ledgers. Its zero value is ready.
type checkerState struct {
	sources          *checker.SourceStore
	sourceBudget     *checker.SourceCacheBudget
	cacheNext        time.Time
	cacheRoot        checkerCacheRoot
	preparationMu    sync.Mutex
	preparation      *checkerPreparationWork
	runMu            sync.Mutex
	recovered        bool
	observationSizes map[string]int
	remoteMu         sync.Mutex // provider I/O never takes runMu
	remoteSizes      map[string]int
	remoteReady      bool
}

// openCheckerSources opens the checker source cache in the reports DB, inside
// the cache budget (made on first use).
func (r *Runtime) openCheckerSources() (err error) {
	if r.checkers.sourceBudget == nil {
		r.checkers.sourceBudget = &checker.SourceCacheBudget{}
	}
	r.checkers.sources, err = checker.OpenSourcesInCacheBudget(r.reports, r.controlPolicy.Cluster, r.Identity.Private, r.checkers.sourceBudget)
	return err
}

// closeCheckerSources closes the source cache. Close calls it just before the
// reports DB that holds it.
func (r *Runtime) closeCheckerSources() error {
	if r.checkers.sources == nil {
		return nil
	}
	return r.checkers.sources.Close()
}
