// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"testing"
)

func zipSaveFixture(t *testing.T) (*Spool, ZIPSavePlan, []byte) {
	t.Helper()
	spool, upload, _, _ := openTestSpool(t, []byte{1})
	body := makeZIP(t, zipInput{name: "Dockerfile", body: "FROM scratch\n"}, zipInput{name: "source", body: "original"})
	plan := ZIPSavePlan{Schema: 1, Tenant: upload.Tenant, Context: upload.Context, ID: "zip-one", Creator: upload.Creator, Root: upload.Root, ContextRevision: 1, PolicyRevision: 1, Dockerfile: "Dockerfile", ExpandedLimit: 1 << 20, Length: int64(len(body)), Digest: sha256.Sum256(body), CreatedAt: 100, ExpiresAt: 1000}
	return spool, plan, body
}

func TestZIPSaveAnswersARepeatedSendWithoutTheBytes(t *testing.T) {
	spool, plan, body := zipSaveFixture(t)
	ctx := context.Background()
	_, key := testScope(1, [32]byte{1})
	saved, err := spool.SaveZIP(ctx, plan, bytes.NewReader(body), key)
	if err != nil || !saved.Valid() || saved.Plan != plan {
		t.Fatal("save", err)
	}
	if stored, found, kept, err := StoredZIPSave(spool.db, plan.Root, plan.Tenant, plan.ID); err != nil || !found || !kept || stored != plan {
		t.Fatal("not kept", err)
	}
	again := plan
	again.CreatedAt, again.ExpiresAt = 200, 1100
	repeated, err := spool.SaveZIP(ctx, again, nil, key)
	if err != nil || repeated.Plan != plan || repeated.Fact.Tree != saved.Fact.Tree || !repeated.Valid() {
		t.Fatal("repeated send", err)
	}
	other := plan
	other.Creator = "someone-else"
	if _, err := spool.SaveZIP(ctx, other, bytes.NewReader(body), key); !errors.Is(err, ErrConflict) {
		t.Fatal("another sender took a kept ID", err)
	}
	reader, err := spool.Open(ctx, saved.Scope, saved.Fact)
	if err != nil {
		t.Fatal(err)
	}
	_ = reader.Close()
}

func TestZIPSaveRefusesWrongBytesAndTakesTheRightOnesAfter(t *testing.T) {
	spool, plan, body := zipSaveFixture(t)
	ctx := context.Background()
	_, key := testScope(1, [32]byte{1})
	wrong := append([]byte(nil), body...)
	wrong[len(wrong)-1] ^= 1
	for name, sent := range map[string][]byte{"changed": wrong, "short": body[:len(body)-1], "long": append(append([]byte(nil), body...), 0)} {
		if _, err := spool.SaveZIP(ctx, plan, bytes.NewReader(sent), key); !errors.Is(err, ErrDigest) {
			t.Fatal(name, err)
		}
	}
	bad := []byte("not a zip")
	notZIP := plan
	notZIP.ID, notZIP.Length, notZIP.Digest = "zip-two", int64(len(bad)), sha256.Sum256(bad)
	if _, err := spool.SaveZIP(ctx, notZIP, bytes.NewReader(bad), key); !errors.Is(err, ErrInvalid) {
		t.Fatal("not a ZIP", err)
	}
	if _, err := spool.SaveZIP(ctx, plan, bytes.NewReader(body), key); err != nil {
		t.Fatal("after refusals", err)
	}
}

func TestZIPSaveIntentIsDroppedWhenAbandoned(t *testing.T) {
	spool, plan, _ := zipSaveFixture(t)
	if err := spool.PlanZIP(plan); err != nil {
		t.Fatal(err)
	}
	other := plan
	other.Digest[0] ^= 1
	if err := spool.PlanZIP(other); !errors.Is(err, ErrConflict) {
		t.Fatal("the ID took other bytes", err)
	}
	unknown := func(string) bool { return false }
	if n, err := UnpublishedZIPBytes(spool.db, plan.Root, plan.Tenant, "", unknown); err != nil || n != 0 {
		t.Fatal("an incomplete save is counted by the folder stores", n, err)
	}
	if partial, err := PartialZIPSaves(spool.db, plan.Root, plan.Tenant, plan.Context, plan.ExpiresAt); err != nil || len(partial) != 0 {
		t.Fatal("not expired yet", err)
	}
	partial, err := PartialZIPSaves(spool.db, plan.Root, plan.Tenant, plan.Context, plan.ExpiresAt+1)
	if err != nil || len(partial) != 1 {
		t.Fatal("expired intent not found", err)
	}
	if err := spool.DropPartialZIP(partial[0]); err != nil {
		t.Fatal(err)
	}
	if n, err := UnpublishedZIPBytes(spool.db, plan.Root, plan.Tenant, "", unknown); err != nil || n != 0 {
		t.Fatal("dropped intent counted", n, err)
	}
}
