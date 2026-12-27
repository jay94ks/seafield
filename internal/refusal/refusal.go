// SPDX-License-Identifier: Apache-2.0

// Package refusal is the closed set of reason codes next to the committed
// refusal texts of the control reducers. A reducer's refusal text is stored in
// the request ledger and never changes; the code names which check refused,
// so a client (sfcli, web) and a log can tell refusals apart that a person
// reads in one sentence. The control call sites use an entry's Text, so text
// and code cannot drift; Lookup finds the code of a committed text without
// anything new being stored. Add entries area by area; never edit the text of
// an entry (golden_test.go pins every one).
package refusal

import (
	"slices"
	"strings"
)

// Entry is one refusal: its code (A-Z, 0-9, _; at most 32) and the committed
// text. With Detail the committed text is Text + ": " + a detail the reducer
// appends (an error, a stage key).
type Entry struct {
	Code, Text string
	Detail     bool
}

var (
	all   []Entry
	extra []string
)

// defineCode names a code that several causes of one shared committed text
// carry (state.RefuseCode); it has no text of its own.
func defineCode(code string) string {
	extra = append(extra, code)
	return code
}

func define(code, text string, detail bool) Entry {
	e := Entry{code, text, detail}
	all = append(all, e)
	return e
}

// Entries lists every entry, in definition order.
func Entries() []Entry { return slices.Clone(all) }

// Codes lists every code once, sorted.
func Codes() []string {
	out := slices.Clone(extra)
	for _, e := range all {
		if !slices.Contains(out, e.Code) {
			out = append(out, e.Code)
		}
	}
	slices.Sort(out)
	return out
}

// Lookup returns the code of a committed refusal text: the entry whose text is
// reason, or (with Detail) reason's text before ": ". The longest matching
// text wins. ok is false for a text without an entry.
func Lookup(reason string) (code string, ok bool) {
	best := -1
	for _, e := range all {
		if reason == e.Text || e.Detail && strings.HasPrefix(reason, e.Text+": ") {
			if len(e.Text) > best {
				best, code, ok = len(e.Text), e.Code, true
			}
		}
	}
	return code, ok
}

// Binding families: the node's bind-inputs, release and settle reports of the
// apps book (control/app_bindings.go).
var (
	AppExecutionNotRunning = define("APP_EXECUTION_NOT_RUNNING", "the app's execution is paused, stopping, closed or failed", false)
	StageNotApplied        = define("STAGE_NOT_APPLIED", "the stage has no applied command for that key", false)
	InputsStageNotApplied  = define("INPUTS_STAGE_NOT_APPLIED", "the inputs stage is not applied or not authorized", false)
	BindInputsNeedsDiffer  = define("BIND_INPUTS_NEEDS_DIFFER", "the task's binding at this generation has other needs and cannot move to the updated inputs", false)
	SocketGrantPending     = define("SOCKET_GRANT_PENDING", "a socket grant is still retiring or a lifecycle change is pending", false)
	ConsumerLimit          = define("CONSUMER_LIMIT", "the consumer limit is reached", false)
	VolumeConsumerCapacity = define("VOLUME_CONSUMER_CAPACITY", "a pinned volume is at its consumer capacity", false)
	NoBindingForTask       = define("NO_BINDING_TO_RELEASE", "no binding of that release for the app and task", false)
	NoBindingForApp        = define("NO_BINDING_TO_RELEASE", "no binding of that release for the app", false)
	BindingClosureMismatch = define("BINDING_CLOSURE_MISMATCH", "the binding closure does not match the task's observation", false)
	BindingReserveRefused  = define("BINDING_RESERVE_REFUSED", "the binding cannot be reserved", true)
	CheckerBindingRefused  = define("CHECKER_BINDING_REFUSED", "the checker binding cannot be reserved", true)
)

// Execution families: an app progress report the deployment execution
// refused (control/app_progress.go). The execution's own InputError code
// follows the text.
var (
	WavePending       = define("REPLACEMENT_WAVE_PENDING", "the execution refused the report: REPLACEMENT_WAVE_PENDING", true)
	DependencyPending = define("DEPENDENCY_PENDING", "the execution refused the report: DEPENDENCY_PENDING", true)
	ActivationPending = define("ACTIVATION_PENDING", "the execution refused the report: ACTIVATION_PENDING", true)
	PlanBaseConflict  = define("PLAN_BASE_CONFLICT", "the execution refused the report: PLAN_BASE_CONFLICT", true)
	ExecutionInputs   = define("APPLICATION_INPUTS_CONFLICT", "the execution refused the report: application input scope, approval, ownership or projection conflict", false)
	ExecutionRefused  = define("EXECUTION_REFUSED", "the execution refused the report", true)
	ImagesNotResolved = define("IMAGES_NOT_RESOLVED", "the images cannot be resolved", true)
)

// Volume registration and growth (control/volume_fixed_registration.go,
// volume_capacity.go, volume_archives.go).
var (
	VolumeSizeNeeded    = define("VOLUME_SIZE_NEEDED", "the storage has a capacity, so a volume there needs a size", false)
	StorageNoRoom       = define("STORAGE_NO_ROOM", "the storage has no room for a volume of this size", false)
	VolumeNameTaken     = define("VOLUME_EXISTS", "a volume already exists at that scope", false)
	VolumePathOverlap   = define("VOLUME_PATH_OVERLAP", "the path overlaps another volume", false)
	VolumeLimitReached  = define("VOLUME_LIMIT_REACHED", "the cluster's limit of volumes is reached", false)
	VolumeHeldByRestore = define("VOLUME_RESTORE_HOLDS_NAME", "a restore holds that volume name", false)
	ArchiveNoRoom       = define("STORAGE_NO_ROOM", "the storage root has no room for the archive", false)
)

// The checks of the apps book's binding sources (validateAppBindingSources):
// a refusal that loads the book fails with one text whichever check broke.
var (
	BindingsSourcesMismatch = defineCode("BINDING_SOURCES_MISMATCH")
	SourceMalformed         = defineCode("BINDING_SOURCE_MALFORMED")
	SourceOriginNeeds       = defineCode("BINDING_SOURCE_ORIGIN_NEEDS")
	TaskClaimMissing        = defineCode("BINDING_TASK_CLAIM_MISSING")
	TaskClaimCommand        = defineCode("BINDING_TASK_CLAIM_COMMAND")
	TaskClaimGoal           = defineCode("BINDING_TASK_CLAIM_GOAL")
	TaskInstance            = defineCode("BINDING_TASK_INSTANCE")
	InstanceOrdinal         = defineCode("BINDING_INSTANCE_ORDINAL")
	InputsClaim             = defineCode("BINDING_INPUTS_CLAIM")
	InputsMissing           = defineCode("BINDING_INPUTS_MISSING")
)

// Causes of a refused binding reservation (deployment.Bindings.Reserve): the
// error text is the one of ErrInputs whichever check refused.
var (
	BindingRenewDiffers   = defineCode("BINDING_RENEW_DIFFERS")
	BindingGenerationUsed = defineCode("BINDING_GENERATION_USED")
	BindingLimit          = defineCode("BINDING_LIMIT")
	BindingRecordDiffers  = defineCode("BINDING_RECORD_DIFFERS")
)
