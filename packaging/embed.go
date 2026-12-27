// SPDX-License-Identifier: Apache-2.0

// Package packaging holds the files the deb installs that a leader also
// writes onto a new VPS, so both come from one source (internal/app).
package packaging

import "embed"

// Files: the systemd units (@LIBDIR@ unfilled) and needrestart's rule.
//
//go:embed systemd/sfcd.service.in systemd/sfed.service.in systemd/sfc-daemons.slice deb/sfcd.needrestart.conf
var Files embed.FS
