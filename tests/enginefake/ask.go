// SPDX-License-Identifier: Apache-2.0

package enginefake

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/engine"
	"io"
	"net/http"
	"strings"
	"syscall"
	"time"

	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/pkg/sfcp/wire"
	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
)

// Requests sfed sends sfcd over the engine session (seafield/docs/
// sfcd-socket.md): purpose 35 volumes, 36 network hooks and 37 image
// content. As with sfed, the action that needs one fails when there is no
// session or sfcd refuses; the fake decides nothing in sfcd's place.

// errNoSFCD is the failure of an action that needs sfcd while the engine
// has no session to it.
var errNoSFCD = errors.New("seafield: no session to sfcd")

// sfcdAnswer is sfcd's answer to one request: its JSON body, the
// descriptors that came with it (the caller owns them) and the data
// chunks that followed, joined.
type sfcdAnswer struct {
	Body []byte
	FDs  []int
	Data []byte
}

// decode reads a's body into v and turns a refusal into an error naming
// its reason.
func (a sfcdAnswer) decode(v any) error {
	var r engine.Reply
	if err := json.Unmarshal(a.Body, &r); err != nil {
		return err
	}
	if r.Result != engine.OpsApplied {
		return &sfcdRefusal{Result: r.Result, Reason: r.Reason}
	}
	if v == nil {
		return nil
	}
	return json.Unmarshal(a.Body, v)
}

// sfcdRefusal is an answer sfcd did not apply.
type sfcdRefusal struct{ Result, Reason string }

func (r *sfcdRefusal) Error() string { return fmt.Sprintf("sfcd answered %s %s", r.Result, r.Reason) }

// refusalStatus is the HTTP status sfed's API gives an action sfcd refused
// for err's reason (errdefs mapping of the sfc drivers), 500 otherwise.
func refusalStatus(err error) int {
	var r *sfcdRefusal
	if !errors.As(err, &r) {
		return http.StatusInternalServerError
	}
	switch r.Reason {
	case engine.OpsNotFound:
		return http.StatusNotFound
	case engine.OpsConflict:
		return http.StatusConflict
	case engine.OpsNotOwner:
		return http.StatusForbidden
	case engine.OpsInvalid:
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

// envelope is a request's first fields for op: a fresh OpID and this
// engine's boot, as sfed sends them.
func (e *Engine) envelope(op string) engine.Request {
	e.mu.Lock()
	defer e.mu.Unlock()
	return engine.Request{Schema: 1, Op: op, OpID: newOpID(), BootID: e.boot}
}

// askSFCD sends sfcd one request, a struct that embeds envelope(op) first
// (sfcd reads only the canonical encoding, so field order matters), and
// reads its answer, descriptors and data to the end of the stream.
func (e *Engine) askSFCD(ctx context.Context, p wire.Purpose, req any) (sfcdAnswer, error) {
	e.mu.Lock()
	s := e.sfcd
	e.mu.Unlock()
	if s == nil {
		return sfcdAnswer{}, errNoSFCD
	}
	st, err := s.Open()
	if err != nil {
		return sfcdAnswer{}, err
	}
	defer st.Close()
	raw, err := json.Marshal(req)
	if err != nil {
		return sfcdAnswer{}, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = st.SetReadDeadline(deadline)
	} else {
		_ = st.SetReadDeadline(time.Now().Add(30 * time.Second))
	}
	if err = engineCodec.WriteFrame(st, wire.Frame{Purpose: p, Kind: 1, Request: st.ID(), Fields: []wire.Field{{Tag: 1, Required: true, Value: raw}}}); err != nil {
		return sfcdAnswer{}, err
	}
	var a sfcdAnswer
	for {
		f, err := engineCodec.ReadFrame(st, 8+32+sfcp.ChunkSize+64)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			closeFDs(a.FDs)
			return sfcdAnswer{}, err
		}
		switch {
		case f.Kind == 2 && a.Body == nil && len(f.Fields) == 1:
			a.Body = f.Fields[0].Value
			a.FDs = st.TakeFDs()
		case f.Kind == 4 && a.Body != nil && len(f.Fields) == 3:
			a.Data = append(a.Data, f.Fields[1].Value...)
		default:
			closeFDs(a.FDs)
			return sfcdAnswer{}, fmt.Errorf("sfcd: unexpected frame kind %d", f.Kind)
		}
	}
	if a.Body == nil {
		return sfcdAnswer{}, errors.New("sfcd: no answer")
	}
	return a, nil
}

func newOpID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// fetchImage reads ref (repository@sha256:…) from sfcd as sfed pulls it
// (purpose 37): the root manifest, a platform manifest when the root is an
// index, then the config blob. Layers are not read; the fake keeps none.
func (e *Engine) fetchImage(ctx context.Context, ref string) (dockerspec.DockerOCIImage, error) {
	var cfg dockerspec.DockerOCIImage
	repo, digest, _ := strings.Cut(ref, "@")
	read := func(op, digest string) ([]byte, string, error) {
		a, err := e.askSFCD(ctx, sfcp.EngineImage, struct {
			engine.Request
			Repository, Digest string
			Offset             uint64
		}{e.envelope(op), repo, digest, 0})
		if err != nil {
			return nil, "", err
		}
		var r struct {
			ContentType string
			Size        int64
		}
		if err = a.decode(&r); err != nil {
			return nil, "", fmt.Errorf("%s %s: %w", op, digest, err)
		}
		if int64(len(a.Data)) != r.Size {
			return nil, "", fmt.Errorf("%s %s: %d of %d bytes", op, digest, len(a.Data), r.Size)
		}
		return a.Data, r.ContentType, nil
	}
	body, media, err := read("manifest", digest)
	if err != nil {
		return cfg, err
	}
	var m struct {
		MediaType string
		Config    struct{ Digest string }
		Manifests []struct {
			Digest   string
			Platform struct{ OS, Architecture string }
		}
	}
	if err = json.Unmarshal(body, &m); err != nil {
		return cfg, err
	}
	if len(m.Manifests) > 0 {
		pick := m.Manifests[0].Digest
		for _, d := range m.Manifests {
			if d.Platform.OS == "linux" && d.Platform.Architecture == "amd64" {
				pick = d.Digest
				break
			}
		}
		if body, media, err = read("manifest", pick); err != nil {
			return cfg, err
		}
		if err = json.Unmarshal(body, &m); err != nil {
			return cfg, err
		}
	}
	if m.Config.Digest == "" {
		return cfg, fmt.Errorf("manifest %s (%s) names no config", digest, media)
	}
	body, _, err = read("blob", m.Config.Digest)
	if err != nil {
		return cfg, err
	}
	return cfg, json.Unmarshal(body, &cfg)
}

func closeFDs(fds []int) {
	for _, fd := range fds {
		_ = syscall.Close(fd)
	}
}
