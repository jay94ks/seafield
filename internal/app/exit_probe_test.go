// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"testing"
	"time"

	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

func TestExitProbeAsksOnlyOnSharedNetworksAndKeepsWhatFailed(t *testing.T) {
	db := map[string]string{"network/bridge/t/a/db": "network/bridge/t/a/db/srv-b"}
	up := false
	var asked []exitConnectRequest
	p := &exitProbe{app: "a", ended: exitTaskRef{Key: "web", Generation: 3},
		networks: map[string]string{"network/bridge/t/a/db": "network/bridge/t/a/db/srv-a"},
		targets: func(_ context.Context, app, service string) ([]exitTarget, error) {
			if service == "far" {
				return []exitTarget{{Task: exitTaskRef{Key: "far", Generation: 1}, Networks: map[string]string{"network/bridge/t/a/back": "x"}}}, nil
			}
			return []exitTarget{{Task: exitTaskRef{Key: "pg", Generation: 7}, Owner: [32]byte{2}, Networks: db}}, nil
		},
		look: func(_ context.Context, bridge, name string) (bool, error) {
			return up && bridge == "network/bridge/t/a/db/srv-a" && name == "pg", nil
		},
		connect: func(_ context.Context, _ [32]byte, q exitConnectRequest) (contract.TCPResult, error) {
			asked = append(asked, q)
			return contract.TCPResult{Connected: up}, nil
		}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if r, err := p.Resolve(ctx, contract.ResolveProbe{Service: "pg"}); err != nil || r.Found {
		t.Fatal(r, err)
	}
	if got := p.outcome(); got.LastFailed != (exitService{"a", "pg"}) || got.Denied != "" {
		t.Fatal(got)
	}
	if _, err := p.Connect(ctx, contract.TCPProbe{Service: "far", Port: 80}); !errors.Is(err, errExitDenied) {
		t.Fatal(err)
	}
	if got := p.outcome(); got.LastFailed != (exitService{"a", "pg"}) || got.Denied == "" || len(asked) != 0 {
		t.Fatal("a refused question counted as a failure or was asked", got, asked)
	}
	// A server that cannot be asked is no answer, never "not connected".
	away := errors.New("the target's server cannot be asked")
	ask := p.connect
	p.connect = func(context.Context, [32]byte, exitConnectRequest) (contract.TCPResult, error) {
		return contract.TCPResult{}, away
	}
	if _, err := p.Connect(ctx, contract.TCPProbe{Service: "pg", Port: 5432}); !errors.Is(err, away) {
		t.Fatal(err)
	}
	p.connect, up = ask, true
	if r, err := p.Connect(ctx, contract.TCPProbe{Service: "pg", Port: 5432}); err != nil || !r.Connected || len(asked) != 1 || asked[0].Target.Generation != 7 || asked[0].Ended.Generation != 3 || asked[0].DeadlineUnixMilli == 0 {
		t.Fatal(r, err, asked)
	}
}
