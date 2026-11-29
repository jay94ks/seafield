// SPDX-License-Identifier: Apache-2.0

package api

// Method names one user query and fixes its request and reply types. On the
// wire its request is Request{Schema, Method, Nonce, Params} and its reply
// Reply{Schema, Code, Data}; Params and Data hold exactly P and R.
// See devel/refactor/09-request-reply-union.md.
type Method[P, R any] struct{ Name string }

// Route says which server answered a query and which member relayed it.
type Route struct{ Node, RelayedBy string }
