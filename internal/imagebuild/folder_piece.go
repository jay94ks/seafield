// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"crypto/sha256"
	"fmt"
	"io"

	"github.com/klauspost/compress/zstd"
)

const (
	// FolderPieceBytes is how much of the need stream one piece carries. Each
	// piece is compressed on its own, so a resumed send depends only on the
	// offsets the node asks for.
	FolderPieceBytes = 1 << 20
	// maxFolderPieceWire bounds a compressed piece: zstd stores a block it
	// cannot shrink, adding a few bytes.
	maxFolderPieceWire = FolderPieceBytes + 1<<10
)

// Pieces calls send with the compressed pieces of needs, in order.
func (f *Folder) Pieces(needs []FolderNeed, send func(compressed []byte) error) error {
	if !validNeeds(f.List, needs) {
		return ErrInvalid
	}
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	if err != nil {
		return err
	}
	defer encoder.Close()
	piece := make([]byte, 0, FolderPieceBytes)
	out := make([]byte, 0, maxFolderPieceWire)
	flush := func() error {
		if len(piece) == 0 {
			return nil
		}
		out = encoder.EncodeAll(piece, out[:0])
		piece = piece[:0]
		return send(out)
	}
	for _, need := range needs {
		if err := func() error {
			name := f.paths[need.Digest]
			file, err := f.root.Open(name)
			if err != nil {
				return fmt.Errorf("cannot open %s", name)
			}
			defer file.Close()
			// The whole file is hashed again: a file edited since the scan
			// stops the send here, with its name.
			hash := sha256.New()
			if _, err := io.CopyN(hash, file, need.Offset); err != nil {
				return fmt.Errorf("%s changed while it was sent", name)
			}
			for left := need.Size - need.Offset; left > 0; {
				n := int(min(left, int64(FolderPieceBytes-len(piece))))
				chunk := piece[len(piece) : len(piece)+n]
				if _, err := io.ReadFull(file, chunk); err != nil {
					return fmt.Errorf("%s changed while it was sent", name)
				}
				_, _ = hash.Write(chunk)
				piece = piece[:len(piece)+n]
				left -= int64(n)
				if len(piece) == FolderPieceBytes {
					if err := flush(); err != nil {
						return err
					}
				}
			}
			if [32]byte(hash.Sum(nil)) != need.Digest {
				return fmt.Errorf("%s changed while it was sent", name)
			}
			return nil
		}(); err != nil {
			return err
		}
	}
	return flush()
}

// pieceDecoder bounds what one received piece can expand to.
func pieceDecoder() (*zstd.Decoder, error) {
	return zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(FolderPieceBytes))
}
