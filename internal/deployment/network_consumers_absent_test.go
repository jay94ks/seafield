// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"
	"testing"
)

// A whole replacement stops a followed singleton and deletes its Task object:
// its step is gone while the kept listener still follows it. Before
// app-followed-absent that made the whole demand computation, and so every
// permit of the app's listeners and DNS, fail; with it the singleton adds no
// demand and refuses nothing.
func TestAbsentFollowedSingletonAddsNoDemandUnderTheFeature(t *testing.T) {
	f, c, ctx := replicaFixture(t)
	c.Sfc.Ingress = &IngressDeclaration{Node: "node-a", Listeners: []ListenerDeclaration{{Shared: "https"}}, Runtime: IngressRuntime{MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, MaxBodyBytes: 1 << 20, BufferBytes: 128 << 10, RequestTimeoutMS: 30000, DialTimeoutMS: 1000, ResponseHeaderTimeoutMS: 2000, HealthIntervalMS: 100}, Routes: []IngressRouteDeclaration{{ID: "web", Host: "app.test", Path: "/", Service: "web", Network: "app", Port: 8080, HealthPath: "/readyz"}, {ID: "db", Host: "app.test", Path: "/db", Service: "db", Network: "app", Port: 3306, HealthPath: "/"}}}
	b, err := CompileApp(c, f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	steps := b.Steps()
	if _, err := NetworkConsumersWith(b.Scope(), steps, false, false); err != nil {
		t.Fatal("complete plan refused", err)
	}
	singleton := ResourceKey("task", "tenant", "php-mysql", "db")
	without := slices.DeleteFunc(slices.Clone(steps), func(s Step) bool { return s.Key == singleton })
	if len(without) == len(steps) {
		t.Fatal("singleton step not found")
	}
	if _, err := NetworkConsumersWith(b.Scope(), without, false, false); err == nil {
		t.Fatal("the old verdict must keep refusing an absent followed singleton")
	}
	demands, err := NetworkConsumersWith(b.Scope(), without, false, true)
	if err != nil {
		t.Fatal("absent followed singleton refused under the feature", err)
	}
	all, _ := NetworkConsumersWith(b.Scope(), steps, false, true)
	if len(demands) >= len(all) {
		t.Fatal("the absent singleton still adds demand", len(demands), len(all))
	}
}
