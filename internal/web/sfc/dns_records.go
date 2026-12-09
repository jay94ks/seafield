// SPDX-License-Identifier: Apache-2.0

package sfc

import "github.com/jay94ks/seafield/internal/cluster/control"

// Domain records (devel/design/dns-records.md): Domain → Record → Slot,
// kept by sfcd in control/dns-records. Writes are plain Changes
// (control.DNSRecordsChange, Expected = the document revision, 0 for a
// domain without records); reads are `dns-records` and `dns-records-plan`.
const (
	ActionDNSRecordAdd    = control.DNSRecordAddAction
	ActionDNSRecordSet    = control.DNSRecordSetAction
	ActionDNSRecordRemove = control.DNSRecordRemoveAction
	ActionDNSSlotAdd      = control.DNSSlotAddAction
	ActionDNSSlotSet      = control.DNSSlotSetAction
	ActionDNSSlotRemove   = control.DNSSlotRemoveAction
	ActionDNSRecordsClear = control.DNSRecordsClearAction
)

// DNSRecordsRead is `dns-records`: one domain's document with each slot's
// values, or (no domain) the summary of the readable documents.
type DNSRecordsRead = control.DNSRecordsView

// DNSRecordsPlan is `dns-records-plan`: the document revision the change
// would write, or its DNS_* refusal (Code, At, Why).
type DNSRecordsPlan = control.DNSRecordsPlanReply
