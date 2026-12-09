// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// maxNodeJobs is how many records one node job book keeps (R18 S4).
const maxNodeJobs = 128

// maxNodeJobsBytes is the stored size of one node job book, reserved
// result space included.
const maxNodeJobsBytes = 4 << 20

// nodeJobRecord is one record of a node job book: an operation id that is
// unique in the book and whether the job may still change.
type nodeJobRecord interface {
	jobID() string
	jobActive() bool
}

// NodeJobs is the stored shape every node job book shares (compact, image
// cache, tunnel reconnect, registry maintenance). Its JSON is the books'
// old shape field for field; the feature keeps its plan and result types.
type NodeJobs[R nodeJobRecord] struct {
	Schema   uint8
	Cluster  [32]byte
	Revision uint64
	Records  []R
}

// readNodeJobs reads book key and checks the shared header. Each book then
// checks its own records.
func readNodeJobs[R nodeJobRecord](p Policy, s state.State, key string) (NodeJobs[R], error) {
	out := NodeJobs[R]{Schema: 1, Cluster: p.Cluster}
	raw, revision, err := readCheckpoint(s, key, p.Cluster, p.TrustRoot)
	if err != nil || raw == nil {
		return out, err
	}
	if canonical(raw, &out) != nil || out.Schema != 1 || out.Cluster != p.Cluster || out.Revision != revision || len(out.Records) > maxNodeJobs {
		return out, ErrCatalog
	}
	return out, nil
}

// Record returns a deep copy of the record for operation id.
func (j NodeJobs[R]) Record(id string) (R, bool) {
	for _, r := range j.Records {
		if r.jobID() == id {
			raw, _ := json.Marshal(r)
			var own R
			_ = json.Unmarshal(raw, &own)
			return own, true
		}
	}
	var zero R
	return zero, false
}

// Quiescent reports that no job may still change.
func (j NodeJobs[R]) Quiescent() bool {
	for _, r := range j.Records {
		if r.jobActive() {
			return false
		}
	}
	return true
}

// Full reports that the book holds no room for another record.
func (j NodeJobs[R]) Full() bool { return len(j.Records) >= maxNodeJobs }

// makeRoom drops the oldest finished records until one more fits, and
// reports false when the book is full of jobs that may still change.
// Finished records are history: a book full of them must not stop the
// next job (근본 수정 6). Records are kept in the order they were begun,
// so the first finished one is the oldest. It never changes j's array.
func (j *NodeJobs[R]) makeRoom() bool {
	for len(j.Records) >= maxNodeJobs {
		i := slices.IndexFunc(j.Records, func(r R) bool { return !r.jobActive() })
		if i < 0 {
			return false
		}
		j.Records = slices.Delete(slices.Clone(j.Records), i, i+1)
	}
	return true
}

// Begin appends r as a new job, first letting the oldest finished records
// go when the book is full. It refuses, with the reason, a book full of
// active jobs, an operation id the book already holds, and (with busy) an
// active job busy says r collides with, such as a second run on the same
// node. With reserve, the active jobs' reserved result bytes must still
// fit the book. On a refusal j is unchanged.
func (j *NodeJobs[R]) Begin(r R, busy func(active R) bool, reserve func(active R) int) (state.Code, string) {
	// Look for the same operation before old records go, so a finished
	// job's operation id is not accepted again in the command that lets
	// its record go.
	for _, row := range j.Records {
		if row.jobID() == r.jobID() {
			return state.NotMet, "a job of that operation exists"
		}
		if busy != nil && row.jobActive() && busy(row) {
			return state.NotMet, "another job is running for the same target"
		}
	}
	book := *j
	if !book.makeRoom() {
		return state.NotMet, "the job records are full of jobs still running"
	}
	next := append(append([]R(nil), book.Records...), r)
	if reserve != nil {
		raw, err := json.Marshal(NodeJobs[R]{Schema: j.Schema, Cluster: j.Cluster, Revision: j.Revision, Records: next})
		reserved := 0
		for _, row := range next {
			if row.jobActive() {
				reserved += reserve(row)
			}
		}
		if err != nil || len(raw)+reserved > maxNodeJobsBytes {
			return state.NotMet, "the job records have no room for the job's result"
		}
	}
	j.Records = next
	return state.Applied, ""
}

// Step applies f to the record for operation id; a missing record is a
// failed condition. f checks the record's own revision and state.
func (j *NodeJobs[R]) Step(id string, f func(r *R) state.Code) state.Code {
	for i := range j.Records {
		if j.Records[i].jobID() != id {
			continue
		}
		row := j.Records[i]
		if code := f(&row); code != state.Applied {
			return code
		}
		j.Records[i] = row
		return state.Applied
	}
	return state.ConditionFailed
}

// checkpoint writes the book with its next revision. tooBig is the code a
// book over maxNodeJobsBytes gets (compact kept Invalid).
func (j NodeJobs[R]) checkpoint(p Policy, s state.State, key string, tooBig state.Code) (map[string][]byte, state.Code) {
	if j.Revision == ^uint64(0) {
		return nil, state.ConditionFailed
	}
	j.Revision++
	raw, err := json.Marshal(j)
	if err != nil || len(raw) > maxNodeJobsBytes {
		return nil, tooBig
	}
	return writeCheckpoint(s, key, p.Cluster, p.TrustRoot, j.Revision, raw)
}
