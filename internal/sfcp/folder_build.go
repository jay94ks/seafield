// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
)

// FolderBuild sends a local folder of a user session to the builder node
// (sfcli build <folder>). One stream is one folder:
//
//   - kind 1 (KindRequest) is the signed Begin: tag 1 the Envelope JSON, tag 2
//     its SHA-256. A member relays it to the builder node as kind 3.
//   - kind 5 (KindRecord) is a step, bound to the Begin by its digest (tag 2):
//     list, piece or commit. The builder node answers with kind 2.
//   - kind 4 (KindChunk) follows a piece step: the compressed piece in frames
//     of at most FolderChunkSize, answered once after the last one, when the
//     piece is on disk.
const FolderBuild Purpose = 49

// FolderChunkSize is the largest payload of one folder chunk.
const FolderChunkSize = 128 << 10

// OpenFolderBuildStream opens the one duplex stream of a folder send.
func (s *Session) OpenFolderBuildStream(ctx context.Context) (Stream, error) {
	return s.openDedicatedStream(ctx)
}

// WriteFolderChunk writes one chunk of a piece: its offset in the piece, the
// bytes, and the digest of the piece step.
func WriteFolderChunk(w io.Writer, request uint64, step [32]byte, offset uint64, data []byte) error {
	if len(data) == 0 || len(data) > FolderChunkSize {
		return ErrFrame
	}
	var off [8]byte
	binary.LittleEndian.PutUint64(off[:], offset)
	return WriteFrame(w, Frame{Purpose: FolderBuild, Kind: KindChunk, Request: request, Fields: []Field{{Tag: 1, Required: true, Value: off[:]}, {Tag: 2, Required: true, Value: data}, {Tag: 3, Required: true, Value: step[:]}}})
}

// FolderChunk returns the payload of f when it is the next chunk of the piece.
func FolderChunk(f Frame, step [32]byte, offset, remaining uint64) ([]byte, error) {
	if f.Kind != KindChunk || len(f.Fields) != 3 || len(f.Fields[0].Value) != 8 {
		return nil, ErrFrame
	}
	data := f.Fields[1].Value
	if binary.LittleEndian.Uint64(f.Fields[0].Value) != offset || !bytes.Equal(f.Fields[2].Value, step[:]) || len(data) == 0 || len(data) > FolderChunkSize || uint64(len(data)) > remaining {
		return nil, ErrFrame
	}
	return data, nil
}
