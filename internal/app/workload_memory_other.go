// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package app

import "github.com/jay94ks/seafield/internal/workload/membudget"

func hostMemory() (membudget.Host, bool) { return membudget.Host{}, false }

func writeSliceBudget(membudget.Budget, uint64) (bool, error) { return false, nil }

func applyDaemonSlice(uint64) (bool, uint64, uint64, uint64) { return false, 0, 0, 0 }

func applyDaemonLow(uint64) (uint64, string) { return 0, "not linux" }

func syncParentLow() (uint64, string) { return 0, "" }
