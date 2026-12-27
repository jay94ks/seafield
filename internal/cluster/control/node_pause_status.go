// SPDX-License-Identifier: Apache-2.0

package control

// PauseStatus is what a paused server says about its own stops.
type PauseStatus struct {
	Schema int
	Node   string
	// Revision is the pause mark the server's record is of (0: none yet).
	Revision uint64
	// Done: nothing is left to stop.
	Done           bool
	Total, Stopped int
	// Left are the containers that are not stopped, at most MaxPauseLeft.
	Left []PauseLeft `json:",omitempty"`
	// Mark and Paused are the pause mark as the asked server has committed
	// it: a later mark that is off says the pause is over.
	Mark   uint64
	Paused bool
}

// PauseLeft is a container a pause has not stopped; Why is set for one it
// left running.
type PauseLeft struct{ Name, Why string }

// MaxPauseLeft bounds PauseStatus.Left.
const MaxPauseLeft = 32
