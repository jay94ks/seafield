// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// DNSRecordsMethod reads one domain's records (control/dns-records) with
// each slot's values (SourceNode slots resolved to the node's external
// addresses), or with no Domain the summary of every readable document.
var DNSRecordsMethod = Method[control.DNSRecordsQuery, control.DNSRecordsView]{Name: "dns-records"}

// DNSRecordsPlanMethod plans one dns-record-*/dns-slot-*/dns-records-clear
// change without writing it: the document revision it would write, or its
// DNS_* refusal.
var DNSRecordsPlanMethod = Method[control.DNSRecordsPlanQuery, control.DNSRecordsPlanReply]{Name: "dns-records-plan"}
