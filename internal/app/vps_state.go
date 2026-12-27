// SPDX-License-Identifier: Apache-2.0

package app

import (
	"sync"

	"github.com/jay94ks/seafield/internal/vps"
)

// vpsState is the VPS part of the Runtime (R18 S7): the provider APIs, the
// leader's watch of VPS servers and accounts, and this server's own traffic
// history. Its zero value is ready; NewRuntime fills watcher and tx.
type vpsState struct {
	// env reaches VPS provider APIs; tests point it at a fake.
	env     vps.Env
	watcher *vpsWatch
	// tx is this server's own traffic history.
	tx *vpsTXRecorder
	// created remembers the instance ID each Create answered, by
	// vpsCreatedKey, in this leader's memory only, until instance-created
	// records it. notes is the last "still creating" reason logged per key.
	createdMu sync.Mutex
	created   map[string]string
	notes     map[string]string
	// ssh is this leader's SSH memory of the servers it sets up, shared
	// by the vps loop and log reads (sshMemory).
	sshOnce sync.Once
	ssh     *vpsSSHMemory
	// retries are the servers an admin asked to retry now (vps_manual.go).
	retries vpsRetries
	// engineNotes: why a server this leader set up got sfcd without the
	// container engine (vps_engine.go). Memory only.
	engineMu    sync.Mutex
	engineNotes map[string]string
}

// sshMemory is the leader's SSH host keys and setup keys.
func (s *vpsState) sshMemory() *vpsSSHMemory {
	s.sshOnce.Do(func() { s.ssh = newVPSSSHMemory() })
	return s.ssh
}

// noteChanged records note for key and says whether it differs from the
// last one, so a creating server logs each new reason once.
func (s *vpsState) noteChanged(key, note string) bool {
	s.createdMu.Lock()
	defer s.createdMu.Unlock()
	if s.notes == nil {
		s.notes = map[string]string{}
	}
	if s.notes[key] == note {
		return false
	}
	s.notes[key] = note
	return true
}

func (s *vpsState) rememberCreated(key, id string) {
	s.createdMu.Lock()
	defer s.createdMu.Unlock()
	if s.created == nil {
		s.created = map[string]string{}
	}
	s.created[key] = id
}

func (s *vpsState) createdID(key string) string {
	s.createdMu.Lock()
	defer s.createdMu.Unlock()
	return s.created[key]
}
