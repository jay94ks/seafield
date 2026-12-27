// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/network/services"
	"net/netip"
	"os"
	"strings"
	"testing"
)

// hsimComputeDocument is the real hsim-compute compose of the web test data
// with the lab's node names mapped onto the fixture's (jay1..jay4 = node-a..d,
// vps-1 = node-e).
func hsimComputeDocument(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../../apps/sfc-web/web/src/lib/testdata/hsim-compute-app.yaml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for from, to := range map[string]string{"jay1": "node-a", "jay2": "node-b", "jay3": "node-c", "jay4": "node-d", "vps-1": "node-e"} {
		text = strings.ReplaceAll(text, from, to)
	}
	// The lab's data volume is an external fixed volume registered by the
	// administrator (node storage and its reports are another fixture); the
	// scenarios do not depend on that, so it is a managed volume on node-a.
	const external = "  hsbpc-data: {external: true, name: hsim-data}\n"
	if !strings.Contains(text, external) {
		t.Fatal("the compose no longer declares hsbpc-data as an external volume")
	}
	text = strings.Replace(text, external, "  hsbpc-data:\n    x-sfc: {node: node-a, uid: 10001, gid: 10001, mode: \"0750\"}\n", 1)
	return []byte(text)
}

// hsimComputeFixture is the five-node cluster the compose runs on.
func hsimComputeFixture(t *testing.T) (*backupCoreFixture, map[string]ed25519.PrivateKey) {
	t.Helper()
	f, keys := newClusterNodes(t, 5)
	for _, node := range []string{"node-a", "node-e"} {
		setNodeGateways(t, f, node, keys[node])
	}
	// node-e is the lab's vps-1: a gateway-only node the tenant does not
	// list and the network does not include.
	catalog, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := catalog.Tenant("tenant")
	f.apply("withdraw-node-e", "set-nodes", tenant.Revision, NodeChangeTo("tenant", tenant.AllowedNodes, clusterNodeNames(4)), state.Applied)
	f.protectedSecret("hsbpc", "HSBPC_TOKEN")
	tunNetwork(t, f, "hsim-net", clusterNodeNames(4))
	definition := services.ManagedDNSDefinition{Schema: 1, Tenant: "tenant", Network: "hsim-net", Policy: services.ManagedDNSPolicy{Enabled: true, Zone: "apps.sfc.test.", TTL: 30, NegativeTTL: 5, Transports: []string{"udp", "tcp"}, Upstreams: []netip.AddrPort{}, MaxQueries: 64, MaxCacheEntries: 256, MaxResponseBytes: 4096, MaxConnections: 16, RequestTimeoutMS: 1000}}
	managedDNSChange(t, f, "net-hsim-dns", "configure-network-dns", 0, definition, state.Applied)
	return f, keys
}

func TestHsimComputePlans(t *testing.T) {
	f, _ := hsimComputeFixture(t)
	features, opts := gatewayDeployFeaturesWith(t, true, true)
	_ = features
	_, err := f.p.AppPlanArtifactWith(f.s, f.session, 10, "tenant", AppPlanRequest{Document: hsimComputeDocument(t), Project: "hsim-compute", Deployment: "deploy"}, opts)
	if err != nil {
		t.Fatal("plan:", err)
	}
}

// The first run: the real compose deploys through all five nodes. Where it
// stops is the finding; the test names the step and the refusal.
func TestHsimComputeDeploysToCompletion(t *testing.T) {
	f, keys := hsimComputeFixture(t)
	features, opts := productionFeatures(t, f)
	run := newAppRun(t, f, keys, "hsim-compute")
	run.begin(hsimComputeDocument(t), features, opts)
	f.commitAppApprovals("hsim-compute", 2)
	if !run.drive() {
		t.Fatalf("the execution stopped: %v", run.stuck)
	}
}

// productionFeatures are the features a begin-app entry of the lab cluster
// carries (every planning feature of this build) and the matching plan
// options, as `sfcli app deploy` builds them.
func productionFeatures(t *testing.T, f *backupCoreFixture) (buildinfo.Features, AppPlanOptions) {
	t.Helper()
	cluster := buildinfo.Own
	op := UserOperation{Change: Change{Action: "begin-app"}}
	features, err := f.p.CommandFeatures(op, f.s, cluster)
	if err != nil {
		t.Fatal(err)
	}
	has := cluster.Has
	return features, AppPlanOptions{IngressSharedRuntime: has(buildinfo.AppIngressSharedRuntimeV1), IngressDomainPermit: has(buildinfo.AppIngressDomainPermitV1), MemoryBudget: has(buildinfo.AppWorkloadMemoryBudgetV1), IngressGatewayGrant: has(buildinfo.AppIngressGatewayGrantV1), NetworkRefOwnShare: has(buildinfo.AppNetworkRefOwnShareV1), GatewayStepNode: has(buildinfo.AppGatewayStepNodeV1), GatewayApproval: has(buildinfo.AppGatewayApprovalV1), GatewayBackendGrant: has(buildinfo.AppGatewayBackendGrantV1), ReplaceAll: has(buildinfo.AppReplaceAllV1), BindingNeeds: has(buildinfo.AppBindingNeedsV1), IngressDefaults: has(buildinfo.AppIngressDefaultsV1), SurgeInputs: has(buildinfo.AppSurgeInputsV1)}
}

// Every service's image changes (the lab's replace-all): the replacement
// starts and the execution is driven as far as the FSM lets it.
func TestHsimComputeReplaceAllImageChange(t *testing.T) {
	f, keys := hsimComputeFixture(t)
	features, opts := productionFeatures(t, f)
	run := newAppRun(t, f, keys, "hsim-compute")
	run.begin(hsimComputeDocument(t), features, opts)
	f.commitAppApprovals("hsim-compute", 2)
	if !run.drive() {
		t.Fatalf("the first deploy stopped: %v", run.stuck)
	}
	run.finish()
	changed := []byte(strings.ReplaceAll(string(hsimComputeDocument(t)), "python:3.12", "python:3.13"))
	// Every service changes and the stop set spans nodes: a rolling deploy is
	// refused, naming the Task that blocks it (the lab's replace-all case).
	_, refused := run.replace(changed, false, features, opts)
	if refused.Code != state.NotMet || !strings.Contains(refused.Reason, "ROLLING_DEPENDENCY_CONFLICT") {
		t.Fatalf("a rolling deploy of an all-services image change: code=%d %q", refused.Code, refused.Reason)
	}
	// With the replace-all request the whole closure retires first, once its
	// servers have the new images.
	phase, result := run.replace(changed, true, features, opts)
	if result.Code != state.Applied || phase != "fetching" {
		t.Fatalf("replace-all: code=%d %q phase=%q", result.Code, result.Reason, phase)
	}
}
