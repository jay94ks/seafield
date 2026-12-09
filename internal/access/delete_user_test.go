// SPDX-License-Identifier: Apache-2.0

package access

import (
	"bytes"
	"errors"
	"testing"
)

func TestDeleteUser(t *testing.T) {
	c := tenant(t, enrolled(t), "first")
	c = put(t, c, "admin", user("alice", false))
	c = member(t, c, "first", "alice", Manager, true)
	before, _ := c.Encode()
	u, _ := c.User("alice")
	// Turned on: refused, and nothing changes.
	if _, err := c.DeleteUser("admin", "alice", u.Revision); !errors.Is(err, ErrUserEnabled) || !errors.Is(err, ErrConflict) {
		t.Fatal("deleted a turned-on account", err)
	}
	if now, _ := c.Encode(); !bytes.Equal(before, now) {
		t.Fatal("a refused delete changed the catalog")
	}
	off := user("alice", false)
	off.Enabled = false
	c = put(t, c, "admin", off)
	u, _ = c.User("alice")
	if _, err := c.DeleteUser("alice", "alice", u.Revision); err == nil {
		t.Fatal("not an administrator")
	}
	if _, err := c.DeleteUser("admin", "admin", 0); err == nil {
		t.Fatal("deleted itself")
	}
	if _, err := c.DeleteUser("admin", "alice", u.Revision+1); !errors.Is(err, ErrConflict) {
		t.Fatal("stale revision", err)
	}
	c, err := c.DeleteUser("admin", "alice", u.Revision)
	c = must(t, c, err)
	if _, ok := c.User("alice"); ok || !c.UserIDRetired("alice") || c.DeletedUsers() != 1 {
		t.Fatal("not deleted")
	}
	if _, ok := c.Membership("first", "alice"); ok {
		t.Fatal("membership kept")
	}
	// The name is free at once; the ID is not.
	again := user("alice", false)
	if _, err := c.PutUser("admin", 0, again); !errors.Is(err, ErrUserIDRetired) {
		t.Fatal("a deleted ID came back", err)
	}
	again.ID = "u2"
	c, err = c.PutUser("admin", 0, again)
	c = must(t, c, err)
	if v, ok := c.Username("alice"); !ok || v.ID != "u2" {
		t.Fatal("name not reusable")
	}
	// Tombstones survive both stored forms.
	raw, _ := c.Encode()
	d, err := Decode(raw)
	if err != nil || !d.UserIDRetired("alice") {
		t.Fatal("decode", err)
	}
	meta, rows, _ := c.Rows()
	if _, ok := rows["d/alice"]; !ok {
		t.Fatal("no tombstone row")
	}
	if d, err = DecodeRows(meta, rows); err != nil || !d.UserIDRetired("alice") {
		t.Fatal("decode rows", err)
	}
	// A tombstone beside a live account of the same ID is refused.
	rows["d/u2"] = []byte(`{"ID":"u2","Revision":1}`)
	if _, err = DecodeRows(meta, rows); err == nil {
		t.Fatal("tombstone of a live account")
	}
}

// A catalog with no tombstone stores the same bytes as before deletes
// existed.
func TestDeleteUserNoTombstoneSameBytes(t *testing.T) {
	c := put(t, enrolled(t), "admin", user("alice", false))
	raw, _ := c.Encode()
	if bytes.Contains(raw, []byte("DeletedUsers")) {
		t.Fatal("empty tombstones are stored")
	}
}

func TestDeleteUserTombstonesFull(t *testing.T) {
	c := put(t, enrolled(t), "admin", user("alice", false))
	off := user("alice", false)
	off.Enabled = false
	c = put(t, c, "admin", off)
	for i := 0; len(c.deleted) < MaxDeletedUsers; i++ {
		c.deleted[string(rune('a'+i%26))+string(rune('0'+i/26%10))+string(rune('a'+i/260))] = 1
	}
	u, _ := c.User("alice")
	if _, err := c.DeleteUser("admin", "alice", u.Revision); !errors.Is(err, ErrTombstonesFull) {
		t.Fatal("full", err)
	}
}
