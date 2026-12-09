// SPDX-License-Identifier: Apache-2.0

package control

import "github.com/jay94ks/seafield/internal/cluster/nodeid"

// tid is a fixed server id for a test server called name: a client picks
// a random one; tests need one they can name.
func tid(name string) string { return nodeid.Derive([32]byte{}, "test/"+name).String() }
