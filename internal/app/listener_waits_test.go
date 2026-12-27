// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
)

func TestListenerWaitLineNamesTheFailedCheck(t *testing.T) {
	step := deployment.Step{Key: "ingress/app/shop/web/http/1", Node: "gate"}
	const head = "listener ingress/app/shop/web/http/1 on gate is not healthy"
	failed := ModuleObservation{Ingress: &ingress.Observation{LastHealthFailure: "upstream-dial-timeout (backend shell 10.1.0.2:8080)"}}
	if got := listenerWaitLine(step, failed, nil); got != head+": last failed backend check: upstream-dial-timeout (backend shell 10.1.0.2:8080)" {
		t.Fatal(got)
	}
	step.Goal = []byte(`{"Routes":[{"Host":"mnn.example","Path":"/mnn-s2","Service":"garage-s2","Port":3900},{"Host":"mnn.example","Path":"/","Service":"web","Port":80}]}`)
	refused := ModuleObservation{Ingress: &ingress.Observation{LastHealthFailure: "garage-s2:3900: GET / answered 403 (backend shell 10.1.0.2:3900)"}}
	if got := listenerWaitLine(step, refused, nil); got != head+": mnn.example/mnn-s2 -> garage-s2:3900: GET / answered 403 (backend shell 10.1.0.2:3900)" {
		t.Fatal(got)
	}
	if got := listenerWaitLine(step, ModuleObservation{}, errors.New("gone")); got != head+": its server did not answer" {
		t.Fatal(got)
	}
}
