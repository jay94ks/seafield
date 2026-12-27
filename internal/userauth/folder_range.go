// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"io"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// ZIPRange is one stretch of a context ZIP held by a sender that gets the file
// a piece at a time.
type ZIPRange struct {
	// Size and Digest describe the whole file.
	Size   int64
	Digest [32]byte
	// Offset is where Data starts in the file; Length is how many bytes Data
	// gives. A nil Data only asks how far the builder node is.
	Offset, Length int64
	Data           io.Reader
	// Commit keeps the file once the builder node holds all of it.
	Commit bool
}

// ZIPRangeSent is where the builder node stands after a ZIPRange.
type ZIPRangeSent struct {
	// Held is how many bytes of the file the builder node holds; the next
	// range starts there.
	Held  int64
	Saved *imagebuild.SavedZIP
}

// SendZIPRange sends the part of one range that the builder node does not yet
// hold, in whole pieces. A range that starts beyond what the node holds sends
// nothing. It returns after the node has released the transfer, so the next
// range can follow at once.
func (c Client) SendZIPRange(base context.Context, peer sfcp.Peer, session access.Session, q FolderBuildBegin, r ZIPRange) (ZIPRangeSent, error) {
	var out ZIPRangeSent
	if q.Context == "" || r.Size <= 0 || r.Size > imagebuild.MaxZIPBytes || r.Offset < 0 || r.Length < 0 || r.Offset > r.Size-r.Length {
		return out, imagebuild.ErrInvalid
	}
	p, q, done, err := c.openFolderSend(base, peer, session, q)
	if err != nil {
		return out, err
	}
	defer done()
	list := imagebuild.FolderList{{Path: imagebuild.ContextZIPName, Kind: imagebuild.FolderFile, Size: r.Size, Digest: r.Digest}}
	body, needs, err := p.exchange(q, list)
	if err != nil {
		return out, err
	}
	out.Held = r.Size
	if len(needs) != 0 {
		if len(needs) != 1 || needs[0].Digest != r.Digest || needs[0].Size != r.Size || needs[0].Offset < 0 || needs[0].Offset >= r.Size {
			return out, sfcp.ErrFrame
		}
		out.Held = needs[0].Offset
		if r.Data != nil && out.Held >= r.Offset && out.Held < r.Offset+r.Length {
			if out.Held, err = p.sendRange(r, out.Held); err != nil {
				return out, err
			}
		}
	}
	if r.Commit && out.Held == r.Size {
		out.Saved, err = p.commit(q, body, list)
		return out, err
	}
	p.release()
	return out, nil
}

// sendRange sends r's bytes from held in pieces and returns the new end. A
// piece shorter than FolderPieceBytes is only the file's last one, so a range
// that ends mid-file leaves its remainder to the next.
func (p *folderSender) sendRange(r ZIPRange, held int64) (int64, error) {
	if _, err := io.CopyN(io.Discard, r.Data, held-r.Offset); err != nil {
		return held, err
	}
	encoder, err := imagebuild.NewPieceEncoder()
	if err != nil {
		return held, err
	}
	defer encoder.Close()
	piece := make([]byte, imagebuild.FolderPieceBytes)
	end := r.Offset + r.Length
	for held < end {
		n := min(int64(imagebuild.FolderPieceBytes), r.Size-held)
		if held+n > end {
			break
		}
		if _, err := io.ReadFull(r.Data, piece[:n]); err != nil {
			return held, err
		}
		if err := p.piece(encoder.Encode(piece[:n])); err != nil {
			return held, err
		}
		held += n
	}
	return held, nil
}

// release ends the stream and waits for the node to end its side.
func (p *folderSender) release() {
	_ = p.stream.Close()
	ctx, cancel := context.WithTimeout(p.ctx, 5*time.Second)
	defer cancel()
	_, _ = readFolderFrame(ctx, p.conn, p.stream, p.id)
}
