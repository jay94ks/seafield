// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// deployOneMoreApp begins the n-th app, which has one ingress line on node-b,
// and runs its steps. It returns the key of the step that was refused.
func deployOneMoreApp(t *testing.T, f *backupCoreFixture, keys map[[32]byte]ed25519.PrivateKey, n int) string {
	t.Helper()
	features, opts := gatewayDeployFeaturesWith(t, true, true)
	name := fmt.Sprintf("gw%d", n)
	document := string(gatewayDiffDocument("node-a"))
	document = strings.Replace(document, "name: gw\n", "name: "+name+"\n", 1)
	document = strings.Replace(document, "10.80.1.40, aliases: [gw]", fmt.Sprintf("10.80.1.%d, aliases: [%s]", 100+n, name), 1)
	// Service names are DNS names on the shared network.
	document = strings.Replace(document, "  web:\n", "  "+name+"web:\n", 1)
	document = strings.Replace(document, "service: web\n", "service: "+name+"web\n", 1)
	document = strings.Replace(document, "path: /\n", fmt.Sprintf("path: /%s\n", name), 1)
	raw, err := f.p.AppPlanArtifactWith(f.s, f.session, 10, "tenant", AppPlanRequest{Document: []byte(document), Project: name, Deployment: "deploy"}, opts)
	if err != nil {
		t.Fatal("plan:", name, err)
	}
	upload := name + "-up"
	f.apply(upload, "begin-app-upload", 0, AppUploadBegin{Tenant: "tenant", App: name, Deployment: "deploy", ID: upload, Length: len(raw), Digest: sha256.Sum256(raw)}, state.Applied)
	for index, start := 0, 0; start < len(raw); index, start = index+1, start+deployment.ArtifactPartBytes {
		f.apply(fmt.Sprintf("%s-part-%d", name, index), "put-app-part", uint64(index+1), AppUploadPart{Tenant: "tenant", ID: upload, Index: index, Data: raw[start:min(len(raw), start+deployment.ArtifactPartBytes)]}, state.Applied)
	}
	_, command := signedBeginCAS(t, f, name+"-begin", 0, f.s.Object(AppsKey).Revision, AppBegin{Tenant: "tenant", App: name, Deployment: "deploy", Upload: upload, Operation: name + "-op"})
	command.Features = features
	applyDownCAS(t, f, command, state.Applied)
	gatewayApp = name
	return gatewaySteps(t, f, keys, true)
}

// Eight lines of 256 requests fill the 2048 of an unraised node limit. The
// ninth app's ingress goal is refused without app-ingress-defaults-kept and
// committed with it.
func TestDeployPastTheUnraisedNodeRequestLimit(t *testing.T) {
	gatewayWithIngressDefaults = true
	defer func() { gatewayWithIngressDefaults, gatewayWithIngressKept, gatewayApp = false, false, "gw" }()
	for _, kept := range []bool{false, true} {
		gatewayWithIngressKept = kept
		f, second := gatewayDiffFixtureOnly(t, true)
		// Nine tasks on node-a need more network consumers than the fixture allows;
		// node-b keeps its default limit.
		for _, scope := range []string{"", "tenant"} {
			resources, err := f.p.Resources(f.s)
			if err != nil {
				t.Fatal(err)
			}
			limit, ok := resources.Quotas.Limit(scope, "node-a")
			if !ok {
				t.Fatal("no limit on node-a")
			}
			expected := limit.Revision
			limit.Revision, limit.MaxConsumers = 0, 64
			f.apply("kept-consumers-"+scope, "set-node-quota", expected, limit, state.Applied)
		}
		keys := map[[32]byte]ed25519.PrivateKey{[32]byte(f.node.Public().(ed25519.PublicKey)): f.node, [32]byte(second.Public().(ed25519.PublicKey)): second}
		for n := 1; n <= 8; n++ {
			if refused := deployOneMoreApp(t, f, keys, n); refused != "" {
				t.Fatalf("kept=%v: app %d refused at %s", kept, n, refused)
			}
		}
		refused := deployOneMoreApp(t, f, keys, 9)
		if kept && refused != "" {
			t.Fatal("with the feature the ninth app is refused at", refused)
		}
		if !kept && !strings.HasPrefix(refused, "ingress/") {
			t.Fatalf("without the feature the ninth ingress goal must be refused, got %q", refused)
		}
	}
}
