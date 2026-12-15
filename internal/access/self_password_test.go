// SPDX-License-Identifier: Apache-2.0

package access

import "testing"

func pw(id string) Credential {
	return Credential{ID: id, Method: Password, VerifierRef: "vault/builtin/system/credentials/initial/" + id + "@1", Enabled: true}
}

// A replaced password ends its own sessions and no other credential's.
func TestReplacedPasswordCutsOnlyItsOwnSessions(t *testing.T) {
	c := enrolled(t).WithCredentialRevisions()
	c = put(t, c, "admin", user("alice", false))
	u, _ := c.User("alice")
	c, err := c.InstallInitialCredential("admin", "alice", u.Revision, pw("pw1"), nil)
	if err != nil {
		t.Fatal(err)
	}
	u, _ = c.User("alice")
	var key, old Credential
	for _, v := range u.Credentials {
		if v.ID == "key" {
			key = v
		}
		if v.ID == "pw1" {
			old = v
		}
	}
	keySession, pwSession := c.SessionCredentialRevision(key), c.SessionCredentialRevision(old)
	if _, ok := c.sessionCredential(u, "pw1", c.AuthRevision(u), pwSession); !ok {
		t.Fatal("fixture: the password session is not valid")
	}
	// The account sets a new password: its key proves it (here: the
	// verifier function) and the old one is turned off in the same entry.
	if _, err = c.InstallSelfPassword("alice", u.Revision, pw("pw2"), false, nil); err == nil {
		t.Fatal("a password account changed it without the current-password check")
	}
	if _, err = c.InstallSelfPassword("alice", u.Revision, pw("pw2"), false, func() bool { return true }); err == nil {
		t.Fatal("a valid key proof replaced a password without the current-password check")
	}
	c, err = c.InstallSelfPassword("alice", u.Revision, pw("pw2"), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	u, _ = c.User("alice")
	if _, ok := c.sessionCredential(u, "pw1", c.AuthRevision(u), pwSession); ok {
		t.Fatal("the replaced password's session survived")
	}
	if _, ok := c.sessionCredential(u, "key", c.AuthRevision(u), keySession); !ok {
		t.Fatal("the key's session was cut by a password change")
	}
	if got := c.EnabledPasswords("alice"); len(got) != 1 || got[0].ID != "pw2" {
		t.Fatal("not exactly the new password", got)
	}
}

func TestSelfPasswordWithoutPasswordNeedsAKeyProof(t *testing.T) {
	c := put(t, enrolled(t).WithCredentialRevisions(), "admin", user("alice", false))
	u, _ := c.User("alice")
	if _, err := c.InstallSelfPassword("alice", u.Revision, pw("pw1"), true, nil); err == nil {
		t.Fatal("no proof accepted")
	}
	if _, err := c.InstallSelfPassword("alice", u.Revision, pw("pw1"), false, func() bool { return false }); err == nil {
		t.Fatal("failed proof accepted")
	}
	if _, err := c.InstallSelfPassword("alice", u.Revision, pw("pw1"), false, func() bool { return true }); err != nil {
		t.Fatal(err)
	}
}
