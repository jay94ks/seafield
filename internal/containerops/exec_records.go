// SPDX-License-Identifier: Apache-2.0

package containerops

import (
	"fmt"
	"strconv"
	"strings"
)

// ExecRecordsFull is the refusal code of an exec that its owner node could
// not record: the node keeps as many exec records as it may, and none of
// them has finished, so none can leave to make room.
const ExecRecordsFull = "EXEC_RECORDS_FULL"

// ExecRecordExpired is the refusal code of an exec-status whose exec
// finished on the owner node and whose record then expired there.
const ExecRecordExpired = "EXEC_RECORD_EXPIRED"

// ExecRecordsFullError is ErrLimit with the number of execs on the node
// that are still running (or whose end the node has not seen).
type ExecRecordsFullError struct{ Running int }

func (e *ExecRecordsFullError) Error() string {
	return fmt.Sprintf("%s: the node keeps no more exec records and %d exec(s) on it are still running; wait for one to finish", ExecRecordsFull, e.Running)
}
func (e *ExecRecordsFullError) Is(target error) bool { return target == ErrLimit }

// execRecordsFullCode is the session record error code that carries it:
// "exec-records-full:N".
const execRecordsFullCode = "exec-records-full:"

// SessionCode is the session error code for e.
func (e *ExecRecordsFullError) SessionCode() string {
	return execRecordsFullCode + strconv.Itoa(max(e.Running, 0))
}

// ParseExecRecordsFull reads a session error code written by SessionCode.
func ParseExecRecordsFull(code string) (*ExecRecordsFullError, bool) {
	digits, ok := strings.CutPrefix(code, execRecordsFullCode)
	if !ok || digits == "" || len(digits) > 6 || digits[0] == '0' && digits != "0" {
		return nil, false
	}
	n, err := strconv.Atoi(digits)
	if err != nil || n < 0 {
		return nil, false
	}
	return &ExecRecordsFullError{Running: n}, true
}

// ExecRecordExpiredError: the exec finished with ExitCode on its owner node,
// and the node has since dropped its record.
type ExecRecordExpiredError struct{ ExitCode int }

func (e *ExecRecordExpiredError) Error() string {
	return fmt.Sprintf("this exec finished with exit code %d and its record on the node has expired", e.ExitCode)
}
