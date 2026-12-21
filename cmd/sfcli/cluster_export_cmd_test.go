// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

func TestParseImportKeyAcceptsHexAndAFile(t *testing.T) {
	hexKey := strings.Repeat("ab", 32)
	k, err := parseImportKey(hexKey)
	if err != nil || k[0] != 0xab || k[31] != 0xab {
		t.Fatalf("hex: %v %x", err, k)
	}
	p := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(p, []byte(hexKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if k2, err := parseImportKey(p); err != nil || k2 != k {
		t.Fatalf("file: %v", err)
	}
	for _, bad := range []string{"", "zz", strings.Repeat("ab", 31)} {
		if _, err := parseImportKey(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestUserSealerMapsItemsAndBoxesByName(t *testing.T) {
	var got api.SealExportQuery
	s := newUserSealer(func(_ context.Context, q api.SealExportQuery) (api.SealExportReply, error) {
		got = q
		return api.SealExportReply{Boxes: []api.SealExportBox{
			{Kind: "secrets", OldID: "/b", OldRevision: 4, Box: []byte("2")},
			{Kind: "secrets", OldID: "/a", OldRevision: 3, Box: []byte("1")},
		}}, nil
	})
	rcpt := [32]byte{9}
	boxes, err := s.Seal(context.Background(), rcpt, []exportbundle.SealRequest{
		{Kind: "secrets", OldID: "/a", AAD: []byte("x")}, {Kind: "secrets", OldID: "/b", AAD: []byte("y")}})
	if err != nil || got.Recipient != rcpt || len(got.Items) != 2 || string(got.Items[1].AAD) != "y" {
		t.Fatalf("query %+v err %v", got, err)
	}
	if len(boxes) != 2 || boxes[0].OldID != "/b" || boxes[0].OldRevision != 4 || string(boxes[1].Box) != "1" {
		t.Fatalf("boxes %+v", boxes)
	}
}

func TestUserSealerPassesARefusalThrough(t *testing.T) {
	want := errors.New("refused")
	s := newUserSealer(func(context.Context, api.SealExportQuery) (api.SealExportReply, error) {
		return api.SealExportReply{}, want
	})
	if _, err := s.Seal(context.Background(), [32]byte{}, nil); !errors.Is(err, want) {
		t.Fatalf("err = %v", err)
	}
}

func TestLimitedBufferStopsAtItsBound(t *testing.T) {
	var b bytes.Buffer
	l := &limitedBuffer{b: &b, left: 4}
	if _, err := l.Write([]byte("abcd")); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Write([]byte("e")); err == nil {
		t.Fatal("wrote past the bound")
	}
}
