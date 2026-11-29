// SPDX-License-Identifier: Apache-2.0

// Package api is the contract of the User purpose: each method's name and
// its request and reply types (Method[P, R]). sfcd, sfcli and sfc-web share
// it. The server's handlers and the client's transport stay in userauth,
// which registers a handler for each method here; this package knows
// nothing of either (devel/refactor/09-request-reply-union.md, 9d).
package api
