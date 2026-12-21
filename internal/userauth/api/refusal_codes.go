// SPDX-License-Identifier: Apache-2.0

package api

// Refusal codes of the apps-book reducers' committed texts (internal/refusal
// names them next to the texts; a test keeps the two lists equal). A client
// shows them; it never decides anything on them.
const (
	RefuseBindingRenewDiffers       = "BINDING_RENEW_DIFFERS"
	RefuseBindingGenerationUsed     = "BINDING_GENERATION_USED"
	RefuseBindingLimit              = "BINDING_LIMIT"
	RefuseBindingRecordDiffers      = "BINDING_RECORD_DIFFERS"
	RefuseBindingSourcesMismatch    = "BINDING_SOURCES_MISMATCH"
	RefuseBindingSourceMalformed    = "BINDING_SOURCE_MALFORMED"
	RefuseBindingSourceOriginNeeds  = "BINDING_SOURCE_ORIGIN_NEEDS"
	RefuseBindingTaskClaimMissing   = "BINDING_TASK_CLAIM_MISSING"
	RefuseBindingTaskClaimCommand   = "BINDING_TASK_CLAIM_COMMAND"
	RefuseBindingTaskClaimGoal      = "BINDING_TASK_CLAIM_GOAL"
	RefuseBindingTaskInstance       = "BINDING_TASK_INSTANCE"
	RefuseBindingInstanceOrdinal    = "BINDING_INSTANCE_ORDINAL"
	RefuseBindingInputsClaim        = "BINDING_INPUTS_CLAIM"
	RefuseBindingInputsMissing      = "BINDING_INPUTS_MISSING"
	RefuseConsumerNodeLimit         = "CONSUMER_NODE_LIMIT"
	RefuseConsumerQuotaMissing      = "CONSUMER_QUOTA_MISSING"
	RefuseConsumerTenantLimit       = "CONSUMER_TENANT_LIMIT"
	RefuseActivationPending         = "ACTIVATION_PENDING"
	RefuseApplicationInputsConflict = "APPLICATION_INPUTS_CONFLICT"
	RefuseAppExecutionNotRunning    = "APP_EXECUTION_NOT_RUNNING"
	RefuseBindingClosureMismatch    = "BINDING_CLOSURE_MISMATCH"
	RefuseBindingReserveRefused     = "BINDING_RESERVE_REFUSED"
	RefuseBindInputsNeedsDiffer     = "BIND_INPUTS_NEEDS_DIFFER"
	RefuseCheckerBindingRefused     = "CHECKER_BINDING_REFUSED"
	RefuseConsumerLimit             = "CONSUMER_LIMIT"
	RefuseDependencyPending         = "DEPENDENCY_PENDING"
	RefuseExecutionRefused          = "EXECUTION_REFUSED"
	RefuseImagesNotResolved         = "IMAGES_NOT_RESOLVED"
	RefuseInputsStageNotApplied     = "INPUTS_STAGE_NOT_APPLIED"
	RefuseNoBindingToRelease        = "NO_BINDING_TO_RELEASE"
	RefusePlanBaseConflict          = "PLAN_BASE_CONFLICT"
	RefuseReplacementWavePending    = "REPLACEMENT_WAVE_PENDING"
	RefuseSocketGrantPending        = "SOCKET_GRANT_PENDING"
	RefuseStageNotApplied           = "STAGE_NOT_APPLIED"
	RefuseVolumeConsumerCapacity    = "VOLUME_CONSUMER_CAPACITY"
)

// RefusalCodes lists the codes above.
var RefusalCodes = []string{
	RefuseBindingRenewDiffers,
	RefuseBindingGenerationUsed,
	RefuseBindingLimit,
	RefuseBindingRecordDiffers,
	RefuseBindingSourcesMismatch,
	RefuseBindingSourceMalformed,
	RefuseBindingSourceOriginNeeds,
	RefuseBindingTaskClaimMissing,
	RefuseBindingTaskClaimCommand,
	RefuseBindingTaskClaimGoal,
	RefuseBindingTaskInstance,
	RefuseBindingInstanceOrdinal,
	RefuseBindingInputsClaim,
	RefuseBindingInputsMissing,
	RefuseConsumerNodeLimit,
	RefuseConsumerQuotaMissing,
	RefuseConsumerTenantLimit,
	RefuseActivationPending,
	RefuseApplicationInputsConflict,
	RefuseAppExecutionNotRunning,
	RefuseBindingClosureMismatch,
	RefuseBindingReserveRefused,
	RefuseBindInputsNeedsDiffer,
	RefuseCheckerBindingRefused,
	RefuseConsumerLimit,
	RefuseDependencyPending,
	RefuseExecutionRefused,
	RefuseImagesNotResolved,
	RefuseInputsStageNotApplied,
	RefuseNoBindingToRelease,
	RefusePlanBaseConflict,
	RefuseReplacementWavePending,
	RefuseSocketGrantPending,
	RefuseStageNotApplied,
	RefuseVolumeConsumerCapacity,
}
