// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"reflect"
	"testing"

	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func TestVolumeMountsOneRowPerServer(t *testing.T) {
	consumers := []volumes.Consumer{{Runner: "c", ID: "1"}, {Runner: "a", ID: "2"}, {Runner: "c", ID: "3", Writable: true}, {Runner: "b", ID: "4"}, {Runner: "d", ID: "5"}}
	got := askVolumeMounts(context.Background(), consumers, func(_ context.Context, c volumes.Consumer) (volumeMountState, string) {
		switch c.Runner {
		case "a":
			return volumeMountState{Mounted: true}, ""
		case "b":
			return volumeMountState{Error: "dial: refused"}, ""
		case "c":
			return volumeMountState{}, api.VolumeMountNoAnswer
		}
		return volumeMountState{}, api.VolumeMountUnknown
	})
	want := []api.VolumeMount{
		{Node: "a", Consumers: 1, State: api.VolumeMounted},
		{Node: "b", Consumers: 1, State: api.VolumeNotMounted, Error: "dial: refused"},
		{Node: "c", Consumers: 2, Writable: true, State: api.VolumeMountNoAnswer},
		{Node: "d", Consumers: 1, State: api.VolumeMountUnknown},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}
