// SPDX-License-Identifier: Apache-2.0

package api

import "github.com/jay94ks/seafield/internal/cluster/control"

// AppHistoryStatusQuery names one app of a tenant.
type AppHistoryStatusQuery struct{ Tenant, App string }

func (q AppHistoryStatusQuery) Valid() bool { return q.Tenant != "" && q.App != "" }

// AppHistoryStatusMethod needs Read in the tenant.
var AppHistoryStatusMethod = Method[AppHistoryStatusQuery, control.AppHistoryStatus]{Name: "app-history-status"}
