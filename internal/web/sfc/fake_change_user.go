// SPDX-License-Identifier: Apache-2.0

package sfc

// ChangeUser changes an account's record behind the web app's back (tests).
func (f *Fake) ChangeUser(username string, change func(*User)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u := f.w.byName(username); u != nil {
		change(&u.rec)
	}
}
