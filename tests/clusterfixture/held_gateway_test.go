// SPDX-License-Identifier: Apache-2.0

//go:build linux

package clusterfixture

import (
	"context"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
)

// A new image together with another health path on a line replaces the
// gateway of that line in the same deploy. The deploy finishes and the
// addresses keep answering.
func TestNewImageWithANewHealthPathFinishes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	p := newProd(t, ctx)
	if got := p.deploy("one", shape{Image: "a"}, deployLimit); got != "one Succeeded" {
		p.report()
		t.Fatal(got)
	}
	p.answersAll("after the first deploy")
	stop := p.watch()
	got := p.deploy("two", shape{Image: "b", Health: "/healthz"}, deployLimit)
	stop()
	if got != "two Succeeded" {
		p.report()
		t.Fatal(got)
	}
	p.answersAll("after the health path changed")
}

// gatewayStage is the app's listener step on the first gateway.
func (p *prod) gatewayStage() (generation uint64, held bool) {
	view, err := p.c.Nodes[0].Runtime.Engine().Read(p.ctx, false)
	if err != nil {
		return 0, false
	}
	apps, _ := p.c.Policy.Apps(view.State)
	e, ok := apps.Execution("shop", "web")
	if !ok {
		return 0, false
	}
	stage, ok := e.Stage("ingress/app/shop/web/http")
	if !ok {
		return 0, false
	}
	if stage.Result != nil {
		generation = stage.Result.Generation
	}
	return generation, stage.Held()
}

// The gateway restarts while it waits for its wave.
func TestHeldGatewayRestartsAndTheDeployFinishes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	p := newProd(t, ctx)
	if got := p.deploy("one", shape{Image: "a"}, deployLimit); got != "one Succeeded" {
		p.report()
		t.Fatal(got)
	}
	restarted := false
	p.tick = func() {
		if _, held := p.gatewayStage(); held && !restarted {
			restarted = true
			if err := p.c.Restart(3); err != nil {
				t.Fatal(err)
			}
		}
	}
	got := p.deploy("two", shape{Image: "b", Health: "/healthz"}, deployLimit)
	p.tick = nil
	if got != "two Succeeded" {
		p.report()
		t.Fatal(got)
	}
	if !restarted {
		t.Fatal("the gateway never waited for its wave")
	}
	p.answersAll("after the restart")
}

// An app planned before the raised gateway limits gets its gateway replaced
// by the first deploy that follows, here with nothing but a new image.
func firstDeployWithRaisedLimits(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	p := newProd(t, ctx, Without(prodIDs[1], buildinfo.AppIngressDefaultsV1.String()))
	if got := p.deploy("one", shape{Image: "a"}, deployLimit); got != "one Succeeded" {
		p.report()
		t.Fatal(got)
	}
	before, _ := p.gatewayStage()
	p.c.Nodes[1].without = nil
	if err := p.c.RestartDaemon(1); err != nil {
		t.Fatal(err)
	}
	p.c.Wait("raised limits on", func() bool {
		return p.c.Nodes[0].Runtime.Engine().ClusterFeatures().Has(buildinfo.AppIngressDefaultsV1)
	})
	time.Sleep(10 * time.Second)
	stop := p.watch()
	got := p.deploy("two", shape{Image: "b"}, deployLimit)
	stop()
	if got != "two Succeeded" {
		p.report()
		t.Fatal(got)
	}
	if after, _ := p.gatewayStage(); after == before {
		t.Fatal("the gateway was updated in place, not replaced:", before, after)
	}
	p.answersAll("after the limits were raised")
}

func TestRaisedGatewayLimitsWithSurgingServices(t *testing.T) {
	t.Setenv("SFC_DEPLOY_WITHOUT", "volume")
	firstDeployWithRaisedLimits(t)
}

func TestRaisedGatewayLimitsWithAVolume(t *testing.T) {
	firstDeployWithRaisedLimits(t)
}

// A deploy that stopped before the cluster had the record stays where it was
// when it gets it, and a file with the earlier health path takes it over.
func TestStoppedHealthDeployIsStillTakenOverAfterTheUpgrade(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	p := newProd(t, ctx, Without(prodIDs[1], buildinfo.AppHeldListenerDrainV1.String()))
	if got := p.deploy("one", shape{Image: "a"}, deployLimit); got != "one Succeeded" {
		p.report()
		t.Fatal(got)
	}
	if got := p.deploy("two", shape{Image: "b", Health: "/healthz"}, 60*time.Second); got != "two Applying" {
		t.Fatal("want the deploy to stop:", got)
	}
	p.c.Nodes[1].without = nil
	if err := p.c.RestartDaemon(1); err != nil {
		t.Fatal(err)
	}
	p.c.Wait("record on", func() bool {
		return p.c.Nodes[0].Runtime.Engine().ClusterFeatures().Has(buildinfo.AppHeldListenerDrainV1)
	})
	if got := p.settle("two", 45*time.Second); got != "two Applying" {
		p.report()
		t.Fatal("the stopped deploy changed:", got)
	}
	if got := p.deploy("three", shape{Image: "c"}, deployLimit); got != "three Succeeded" {
		p.report()
		t.Fatal(got)
	}
	p.answersAll("after the take-over")
}

// The same for a deploy that stopped on the raised limits: another file takes
// it over once the cluster has the record.
func TestStoppedRaisedLimitsDeployIsTakenOverWithSurgingServices(t *testing.T) {
	t.Setenv("SFC_DEPLOY_WITHOUT", "volume")
	takeOverStoppedRaisedLimits(t)
}

func TestStoppedRaisedLimitsDeployIsTakenOverWithAVolume(t *testing.T) {
	takeOverStoppedRaisedLimits(t)
}

func takeOverStoppedRaisedLimits(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	p := newProd(t, ctx, Without(prodIDs[1], buildinfo.AppIngressDefaultsV1.String(), buildinfo.AppHeldListenerDrainV1.String()))
	if got := p.deploy("one", shape{Image: "a"}, deployLimit); got != "one Succeeded" {
		p.report()
		t.Fatal(got)
	}
	p.c.Nodes[1].without = []string{buildinfo.AppHeldListenerDrainV1.String()}
	if err := p.c.RestartDaemon(1); err != nil {
		t.Fatal(err)
	}
	p.c.Wait("raised limits on", func() bool {
		return p.c.Nodes[0].Runtime.Engine().ClusterFeatures().Has(buildinfo.AppIngressDefaultsV1)
	})
	time.Sleep(10 * time.Second)
	if got := p.deploy("two", shape{Image: "b"}, 60*time.Second); got != "two Applying" {
		t.Fatal("want the deploy to stop:", got)
	}
	p.c.Nodes[1].without = nil
	if err := p.c.RestartDaemon(1); err != nil {
		t.Fatal(err)
	}
	p.c.Wait("record on", func() bool {
		return p.c.Nodes[0].Runtime.Engine().ClusterFeatures().Has(buildinfo.AppHeldListenerDrainV1)
	})
	if got := p.deploy("three", shape{Image: "c"}, deployLimit); got != "three Succeeded" {
		p.report()
		t.Fatal(got)
	}
	p.answersAll("after the take-over")
}
