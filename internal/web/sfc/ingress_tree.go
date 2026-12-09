// SPDX-License-Identifier: Apache-2.0

package sfc

import "github.com/jay94ks/seafield/internal/userauth/api"

// IngressTreeRead is `ingress-tree`: the records the session may read in a
// scope and the book's root object revision.
type IngressTreeRead = api.IngressTreeReply

// IngressTreePlan is `ingress-tree-plan`: the records the change would
// write (Changed, Warnings) at tree Revision, or the refusal (Code is an
// INGRESS_* code, At the address or ID it is about, Why the detail).
type IngressTreePlan = api.IngressTreePlanReply
