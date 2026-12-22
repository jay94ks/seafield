// SPDX-License-Identifier: Apache-2.0

package vpnforward

import (
	"fmt"
	"sync"

	"github.com/jay94ks/seafield/internal/logsub"
)

// maxLogApps bounds the apps one node keeps log keys for; an app past it
// shares the plain key, so a stranger cannot grow the key map.
const maxLogApps = 256

// AppKeys names the log keys of "log on change" reasons per app: one app's
// refusal flipping must not make another app's refusal log again on every
// packet. The set is bounded.
type AppKeys struct {
	mu   sync.Mutex
	apps map[[32]byte]bool
}

// Key is prefix for app (a short fingerprint is appended), or the plain
// prefix when the bound is reached.
func (k *AppKeys) Key(prefix string, app [32]byte) string {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.apps[app] {
		if len(k.apps) >= maxLogApps {
			return prefix
		}
		if k.apps == nil {
			k.apps = map[[32]byte]bool{}
		}
		k.apps[app] = true
	}
	return fmt.Sprintf("%s/%x", prefix, app[:4])
}

// Forget clears app's keys under the prefixes and stops tracking it.
func (k *AppKeys) Forget(app [32]byte, prefixes ...string) {
	k.mu.Lock()
	delete(k.apps, app)
	k.mu.Unlock()
	for _, p := range prefixes {
		logsub.ClearChanged(logsub.Network, fmt.Sprintf("%s/%x", p, app[:4]))
	}
}
