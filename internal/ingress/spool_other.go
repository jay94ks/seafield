// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package ingress

import (
	"math"
	"os"
)

func freeBytes(*os.File) (int64, error) { return math.MaxInt64, nil }
func writeBack(*os.File, int64, int)    {}
func dropCache(*os.File, int64, int)    {}
