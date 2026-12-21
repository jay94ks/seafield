// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/logsub/logtest"
)

type passItem struct{ tenant, app string }

// One app's failing stage holds that app only: the other app's stage still
// runs and its change ends the stage as before, the failure comes back once,
// the hold logs once however many passes repeat it, and the release logs once.
func TestOneAppsFailingStageDoesNotStopTheOtherApp(t *testing.T) {
	log := logtest.Start(t)
	items := []passItem{{"shop", "web"}, {"shop", "api"}}
	who := func(i passItem) (string, string) { return i.tenant, i.app }
	bad := errors.New("report refused")
	failing := true
	var ran []string
	step := func(i passItem) (bool, error) {
		ran = append(ran, i.app)
		if i.app == "web" && failing {
			return false, bad
		}
		return i.app == "api", nil
	}
	for range 3 {
		ran = nil
		changed, err := holdEachApp("engine-restart", items, who, step)
		if !changed || !errors.Is(err, bad) || len(ran) != 2 {
			t.Fatalf("changed %v, error %v, ran %v", changed, err, ran)
		}
	}
	log.Once("waiting: pass/engine-restart/shop/web: held: report refused")
	log.Never("pass/engine-restart/shop/api")
	failing = false
	if _, err := holdEachApp("engine-restart", items, who, step); err != nil {
		t.Fatal(err)
	}
	log.Once("wait over: pass/engine-restart/shop/web")
}

// A stage with nothing to tell apart holds itself and logs once.
func TestHoldStageLogsOnceAndReleases(t *testing.T) {
	log := logtest.Start(t)
	bad := errors.New("scan failed")
	for range 3 {
		if err := holdStage("volume-files", bad); !errors.Is(err, bad) {
			t.Fatal(err)
		}
	}
	log.Once("waiting: pass/volume-files: held: scan failed")
	if err := holdStage("volume-files", nil); err != nil {
		t.Fatal(err)
	}
	log.Once("wait over: pass/volume-files")
}

// A read failure logs once per reason, and again after a recovery.
func TestReadBarrierLogsAgainAfterARecovery(t *testing.T) {
	log := logtest.Start(t)
	bad := errors.New("engine closed")
	for range 3 {
		if err := readBarrier("ReadApps", bad); !errors.Is(err, bad) {
			t.Fatal(err)
		}
	}
	log.Once("reading ReadApps failed: engine closed")
	if err := readBarrier("ReadApps", nil); err != nil {
		t.Fatal(err)
	}
	_ = readBarrier("ReadApps", bad)
	if n := log.Count("reading ReadApps failed: engine closed"); n != 2 {
		t.Fatalf("logged %d times, want 2 (once before and once after the recovery)", n)
	}
}
