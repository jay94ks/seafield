// SPDX-License-Identifier: Apache-2.0

package nodearchive

import "testing"

func TestRecordCutoverTunnelKeepsEveryDevice(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"mta", "mtb"} {
		if err := RecordCutoverTunnel(dir, CutoverTunnel{Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ReadCutoverTunnels(dir)
	if err != nil || len(got) != 2 || got[0].Name != "mta" || got[1].Name != "mtb" {
		t.Fatal(got, err)
	}
}
