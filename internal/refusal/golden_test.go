// SPDX-License-Identifier: Apache-2.0

package refusal

import (
	"regexp"
	"strings"
	"testing"
)

// golden pins every committed refusal text: a refusal text is stored in the
// request ledger of every replica, so an edit would make the same entry read
// differently on two builds. Add rows; never edit one.
var golden = map[string]string{
	"the storage has a capacity, so a volume there needs a size":                                            "VOLUME_SIZE_NEEDED",
	"the storage has no room for a volume of this size":                                                     "STORAGE_NO_ROOM",
	"a volume already exists at that scope":                                                                 "VOLUME_EXISTS",
	"the path overlaps another volume":                                                                      "VOLUME_PATH_OVERLAP",
	"the cluster's limit of volumes is reached":                                                             "VOLUME_LIMIT_REACHED",
	"a restore holds that volume name":                                                                      "VOLUME_RESTORE_HOLDS_NAME",
	"the storage root has no room for the archive":                                                          "STORAGE_NO_ROOM",
	"the app's execution is paused, stopping, closed or failed":                                             "APP_EXECUTION_NOT_RUNNING",
	"the stage has no applied command for that key":                                                         "STAGE_NOT_APPLIED",
	"the inputs stage is not applied or not authorized":                                                     "INPUTS_STAGE_NOT_APPLIED",
	"the task's binding at this generation has other needs and cannot move to the updated inputs":           "BIND_INPUTS_NEEDS_DIFFER",
	"a socket grant is still retiring or a lifecycle change is pending":                                     "SOCKET_GRANT_PENDING",
	"the consumer limit is reached":                                                                         "CONSUMER_LIMIT",
	"a pinned volume is at its consumer capacity":                                                           "VOLUME_CONSUMER_CAPACITY",
	"no binding of that release for the app and task":                                                       "NO_BINDING_TO_RELEASE",
	"no binding of that release for the app":                                                                "NO_BINDING_TO_RELEASE",
	"the binding closure does not match the task's observation":                                             "BINDING_CLOSURE_MISMATCH",
	"the binding cannot be reserved":                                                                        "BINDING_RESERVE_REFUSED",
	"the checker binding cannot be reserved":                                                                "CHECKER_BINDING_REFUSED",
	"the execution refused the report: REPLACEMENT_WAVE_PENDING":                                            "REPLACEMENT_WAVE_PENDING",
	"the execution refused the report: DEPENDENCY_PENDING":                                                  "DEPENDENCY_PENDING",
	"the execution refused the report: ACTIVATION_PENDING":                                                  "ACTIVATION_PENDING",
	"the execution refused the report: PLAN_BASE_CONFLICT":                                                  "PLAN_BASE_CONFLICT",
	"the execution refused the report: application input scope, approval, ownership or projection conflict": "APPLICATION_INPUTS_CONFLICT",
	"the execution refused the report":                                                                      "EXECUTION_REFUSED",
	"the images cannot be resolved":                                                                         "IMAGES_NOT_RESOLVED",
}

func TestEveryEntryIsPinnedByTheGoldenTable(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range Entries() {
		want, ok := golden[e.Text]
		if !ok || want != e.Code {
			t.Errorf("entry %q (%s) is not pinned as %q", e.Text, e.Code, want)
		}
		if seen[e.Text] {
			t.Errorf("text %q is defined twice", e.Text)
		}
		seen[e.Text] = true
	}
	for text := range golden {
		if !seen[text] {
			t.Errorf("golden text %q has no entry (an entry was removed or its text edited)", text)
		}
	}
}

func TestCodesAreClosedAndShort(t *testing.T) {
	form := regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,31}$`)
	for _, c := range Codes() {
		if !form.MatchString(c) {
			t.Errorf("code %q is not A-Z, 0-9, _ (at most 32)", c)
		}
	}
}

func TestLookupFindsTheLongestMatchingText(t *testing.T) {
	for reason, want := range map[string]string{
		"the consumer limit is reached":                                                                         "CONSUMER_LIMIT",
		"the binding cannot be reserved: access denied":                                                         "BINDING_RESERVE_REFUSED",
		"the checker binding cannot be reserved: access denied":                                                 "CHECKER_BINDING_REFUSED",
		"the execution refused the report: REPLACEMENT_WAVE_PENDING: workload/inputs/a/b/c":                     "REPLACEMENT_WAVE_PENDING",
		"the execution refused the report: some other error":                                                    "EXECUTION_REFUSED",
		"the execution refused the report: application input scope, approval, ownership or projection conflict": "APPLICATION_INPUTS_CONFLICT",
	} {
		if got, ok := Lookup(reason); !ok || got != want {
			t.Errorf("Lookup(%q) = %q %v, want %q", reason, got, ok, want)
		}
	}
	for _, reason := range []string{"", "something else", "the consumer limit is reached later", strings.Repeat("x", 300)} {
		if got, ok := Lookup(reason); ok {
			t.Errorf("Lookup(%q) = %q, want no entry", reason, got)
		}
	}
}
