// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/observability"
)

// After a node key rotation the node's current key publishes the
// measurements of a Task still owned by the key it was made with (lab jay2,
// 2026-12-01: x8app w2 stayed "unknown" from the rotation on). The task row
// takes them; a measurement from another member's key still does not count.
func TestTaskMeasurementFromTheRotatedNodeKeyCounts(t *testing.T) {
	f, o, _ := observedTaskFixture(t, "local")
	_, next, _ := ed25519.GenerateKey(nil)
	rotateNodeKey(t, f, "node-a", "rotate-measure", f.node, next)
	measure := func(signer ed25519.PrivateKey) observability.Report {
		task := observability.Task{Tenant: "tenant", App: "source-app", Deployment: "deploy", Key: o.Key, Native: o.Native, Generation: o.Generation, Revision: o.Revision, Fact: containerops.TaskFact{Name: "exact-native", State: "running", RestartCount: 1}, StartedAt: "2026-11-21T00:00:00Z"}
		report := observability.Report{Kind: "node-observation", Schema: 1, Cluster: f.p.Cluster, Node: "node-a", Key: [32]byte(signer.Public().(ed25519.PublicKey)), Index: f.s.Index(), At: 10000, Task: &task}
		report.Signature = ed25519.Sign(signer, observability.SigningBytes(report))
		return report
	}
	page, err := f.p.TaskPage(f.s, f.session, 10, TaskSelection{Tenant: "tenant"}, "", []observability.Report{measure(next)})
	if err != nil || len(page.Tasks) != 1 || page.Tasks[0].Observed != "running" || page.Tasks[0].RestartCount == nil || *page.Tasks[0].RestartCount != 1 {
		t.Fatal("the rotated key's measurement of its original Task was dropped", err, page)
	}
	page, err = f.p.TaskPage(f.s, f.session, 10, TaskSelection{Tenant: "tenant"}, "", []observability.Report{measure(f.node)})
	if err != nil || len(page.Tasks) != 1 || page.Tasks[0].RestartCount != nil && *page.Tasks[0].RestartCount == 1 {
		t.Fatal("the replaced key still measures after the rotation", err, page)
	}
}
