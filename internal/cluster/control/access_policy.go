// SPDX-License-Identifier: Apache-2.0

package control

// AccessPolicyAction sets the cluster's access and refresh token lifetimes
// (user account contract (1)): payload access.AccessPolicyChange with only
// the changed fields, Change.Expected the policy revision it was read at (0
// before the first change). A catalog action, committed with the accounts
// whose tokens it times. Only a system administrator, on the user path.

const AccessPolicyAction = "set-access-policy"
