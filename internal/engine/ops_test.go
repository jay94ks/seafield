// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

type opsMountRequest struct {
	Request
	Name    string
	MountID string
}

type opsMountAnswer struct {
	Reply
	ReadOnly bool
}

func opsBody(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func opsAnswer(t *testing.T, raw []byte) opsMountAnswer {
	t.Helper()
	var a opsMountAnswer
	if err := json.Unmarshal(raw, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestOpsTableAnswersAndMapsErrors(t *testing.T) {
	var fail error
	var sent *os.File
	table, err := NewOpsTable(OpsOp(OpsVolume, "mount", func(_ context.Context, q opsMountRequest) (opsMountAnswer, []*os.File, error) {
		if fail != nil {
			return opsMountAnswer{}, []*os.File{sent}, fail
		}
		return opsMountAnswer{ReadOnly: q.Name == "ro"}, []*os.File{sent}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sent = dir
	req := opsMountRequest{Request: Request{Schema: 1, Op: "mount", OpID: "op1", BootID: "boot2"}, Name: "ro", MountID: "m"}
	ans := table.Serve(context.Background(), OpsVolume, opsBody(t, req))
	raw, files := ans.Body, ans.Files
	a := opsAnswer(t, raw)
	if a.Result != OpsApplied || !a.ReadOnly || a.OpID != "op1" || len(files) != 1 || len(a.Fds) != 1 || a.Fds[0] != 0 {
		t.Fatalf("applied answer %s files %d", raw, len(files))
	}

	cases := map[string]struct {
		purpose OpsPurpose
		body    []byte
		fail    error
		result  string
		reason  string
	}{
		"refusal":         {OpsVolume, opsBody(t, req), OpsRefuse(OpsNotReady, errors.New("moving")), OpsNotApplied, OpsNotReady},
		"other error":     {OpsVolume, opsBody(t, req), errors.New("disk"), OpsUnknown, ""},
		"unknown field":   {OpsVolume, []byte(`{"Schema":1,"Op":"mount","OpID":"op1","BootID":"boot2","Name":"x","MountID":"m","Extra":1}`), nil, OpsNotApplied, OpsInvalid},
		"duplicate key":   {OpsVolume, []byte(`{"Schema":1,"Op":"mount","OpID":"op1","BootID":"boot2","Name":"x","Name":"y","MountID":"m"}`), nil, OpsNotApplied, OpsInvalid},
		"unknown op":      {OpsVolume, []byte(`{"Schema":1,"Op":"nope","OpID":"op1","BootID":"boot2"}`), nil, OpsNotApplied, OpsInvalid},
		"other purpose":   {OpsNetwork, opsBody(t, req), nil, OpsNotApplied, OpsInvalid},
		"no op id":        {OpsVolume, []byte(`{"Schema":1,"Op":"mount","OpID":"","BootID":"boot2","Name":"x","MountID":"m"}`), nil, OpsNotApplied, OpsInvalid},
		"schema":          {OpsVolume, []byte(`{"Schema":2,"Op":"mount","OpID":"op1","BootID":"boot2","Name":"x","MountID":"m"}`), nil, OpsNotApplied, OpsInvalid},
		"not json":        {OpsVolume, []byte(`nope`), nil, OpsNotApplied, OpsInvalid},
		"bad reason kept": {OpsVolume, opsBody(t, req), OpsRefuse("made-up", nil), OpsUnknown, ""},
	}
	for name, c := range cases {
		fail = c.fail
		f, err := os.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		sent = f
		got := table.Serve(context.Background(), c.purpose, c.body)
		raw, files := got.Body, got.Files
		a := opsAnswer(t, raw)
		if a.Result != c.result || a.Reason != c.reason || len(files) != 0 || len(a.Fds) != 0 || a.ReadOnly {
			t.Errorf("%s: answer %s files %d", name, raw, len(files))
		}
		if c.fail != nil {
			if _, err := f.Stat(); err == nil {
				t.Errorf("%s: descriptor left open on failure", name)
			}
		}
		_ = f.Close()
	}
	for _, f := range files {
		_ = f.Close()
	}
}

func TestOpsNewTableRefusesConflicts(t *testing.T) {
	fn := func(context.Context, opsMountRequest) (opsMountAnswer, []*os.File, error) {
		return opsMountAnswer{}, nil, nil
	}
	for name, list := range map[string][]OpsEntry{
		"duplicate":       {OpsOp(OpsVolume, "mount", fn), OpsOp(OpsVolume, "mount", fn)},
		"empty op":        {OpsOp(OpsVolume, "", fn)},
		"unknown purpose": {OpsOp(OpsPurpose(32), "mount", fn)},
	} {
		if _, err := NewOpsTable(list...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := NewOpsTable(OpsOp(OpsVolume, "mount", fn), OpsOp(OpsNetwork, "mount", fn)); err != nil {
		t.Fatalf("same op name on two purposes: %v", err)
	}
}

type opsCloser struct {
	*strings.Reader
	closed bool
}

func (c *opsCloser) Close() error { c.closed = true; return nil }

func TestOpsStreamOpHandsOverOrClosesTheStream(t *testing.T) {
	var fail error
	var s *opsCloser
	table, err := NewOpsTable(OpsStreamOp(OpsImage, "blob", func(_ context.Context, q opsMountRequest) (opsMountAnswer, io.ReadCloser, error) {
		s = &opsCloser{Reader: strings.NewReader("bytes")}
		return opsMountAnswer{}, s, fail
	}))
	if err != nil {
		t.Fatal(err)
	}
	req := opsBody(t, opsMountRequest{Request: Request{Schema: 1, Op: "blob", OpID: "op1", BootID: "boot2"}})
	got := table.Serve(context.Background(), OpsImage, req)
	if opsAnswer(t, got.Body).Result != OpsApplied || got.Stream != s || s.closed {
		t.Fatalf("applied stream: %s", got.Body)
	}
	fail = OpsRefuse(OpsNotFound, nil)
	got = table.Serve(context.Background(), OpsImage, req)
	if a := opsAnswer(t, got.Body); a.Result != OpsNotApplied || a.Reason != OpsNotFound || got.Stream != nil || !s.closed {
		t.Fatalf("refused stream: %s", got.Body)
	}
}
