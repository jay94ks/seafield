// SPDX-License-Identifier: Apache-2.0

package api

type RaftCompactNode struct {
	Operation, User, State, Code          string
	At                                    uint64
	SnapshotIndex, SnapshotBytes          uint64
	LogEntriesBefore, LogEntriesAfter     uint64
	LogFileBytesBefore, LogFileBytesAfter uint64
	LogUsedBytesBefore, LogUsedBytesAfter uint64
	LogKnown, LogFileKnown, LogUsedKnown  bool
	DurationMillis                        uint64
	ConfigRestored, TargetMet             bool
}
