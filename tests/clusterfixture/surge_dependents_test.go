// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import "testing"

// Changing a service an unchanged one on its server depends on replaces both
// side by side: every request is answered all along
// (app-surge-dependents).
func TestChangeUnderAnUnchangedDependentKeepsServing(t *testing.T) {
	p := startProd(t)
	p.must("dependent", shape{Image: "b", Dependent: true})
	stop := p.watch()
	p.must("changed", shape{Image: "b", ShellImage: "a", Dependent: true})
	p.kept(stop)
}
