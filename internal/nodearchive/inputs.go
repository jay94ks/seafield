// SPDX-License-Identifier: Apache-2.0

package nodearchive

// InputsMemoryDir is where sfcd mounts the tmpfs of secret inputs, below the
// data directory (bootstrap.InputMemoryDir; a test in cmd/sfcd keeps them equal).
const InputsMemoryDir = "workload/inputs-memory"
