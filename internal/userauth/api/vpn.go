// SPDX-License-Identifier: Apache-2.0

package api

import "github.com/jay94ks/seafield/internal/cluster/control"

// VPNMethod reads the virtual apps and the reserved client addresses.
var VPNMethod = Method[control.VPNQuery, control.VPNPage]{Name: "vpn"}
