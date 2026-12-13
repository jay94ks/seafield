// SPDX-License-Identifier: Apache-2.0

package config

import "testing"

func TestDaemonMemoryDefaultsToTenPercentAndRejectsTypos(t *testing.T) {
	const ram = 2 << 30
	for _, c := range []struct {
		in   string
		want uint64
		set  bool
	}{
		{"", ram / 10, false},
		{"10%", ram / 10, true},
		{"25%", ram / 4, true},
		{"512MiB", 512 << 20, true},
		{"1GiB", 1 << 30, true},
		{"1%", 128 << 20, true}, // held to the floor
	} {
		got, set, err := (Memory{Daemons: c.in}).DaemonsBytes(ram)
		if err != nil || set != c.set || got < c.want-1 || got > c.want+1 {
			t.Errorf("%q: %d %v %v, want %d %v", c.in, got, set, err, c.want, c.set)
		}
	}
	for _, bad := range []string{"0%", "101%", "abc", "64MiB", "10 GB", "-1GiB", "0MiB"} {
		if _, _, err := (Memory{Daemons: bad}).DaemonsBytes(ram); err == nil {
			t.Errorf("%q accepted", bad)
		}
		if (Memory{Daemons: bad}).Validate() == nil {
			t.Errorf("%q passes Validate", bad)
		}
	}
}

func TestMemoryReserveAndWorkloadSwapOverrides(t *testing.T) {
	const ram, swap = 8 << 30, 4 << 30
	if _, set, err := (Memory{}).ReserveBytes(ram); set || err != nil {
		t.Fatal("empty reserve is derived", set, err)
	}
	for _, c := range []struct {
		in   string
		want uint64
	}{{"12%", ram * 12 / 100}, {"1GiB", 1 << 30}, {"50%", ram / 2}, {"100GiB", ram / 2}} {
		got, set, err := (Memory{Reserve: c.in}).ReserveBytes(ram)
		if err != nil && c.in != "100GiB" || !set || got < c.want-1 || got > c.want+1 {
			t.Errorf("reserve %q: %d %v %v, want %d", c.in, got, set, err, c.want)
		}
	}
	for _, bad := range []string{"0%", "51%", "64MiB", "x", "-1GiB"} {
		if (Memory{Reserve: bad}).Validate() == nil {
			t.Errorf("reserve %q accepted", bad)
		}
	}
	for _, c := range []struct {
		in   string
		want uint64
	}{{"50%", swap / 2}, {"100%", swap}, {"1GiB", 1 << 30}, {"64GiB", swap}} {
		got, set, err := (Memory{WorkloadSwap: c.in}).WorkloadSwapBytes(swap)
		if err != nil || !set || got != c.want {
			t.Errorf("workloadSwap %q: %d %v %v, want %d", c.in, got, set, err, c.want)
		}
	}
	for _, bad := range []string{"0%", "101%", "32MiB", "x"} {
		if (Memory{WorkloadSwap: bad}).Validate() == nil {
			t.Errorf("workloadSwap %q accepted", bad)
		}
	}
}
