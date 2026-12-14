// SPDX-License-Identifier: Apache-2.0

package sfcp

import "context"

// RegistryPush carries one image push of a user session (sfcli image push)
// to the serving node, which writes it to the registry's owner. One stream is
// one repository:
//
//   - kind 1 (KindRequest) is the signed Begin, like ImageContent's request:
//     tag 1 the Envelope JSON, tag 2 its SHA-256. It is the only frame that
//     is signed and authorized; the node answers with kind 2.
//   - kind 5 (KindRecord) is a Step, bound to the Begin by its digest (tag 2):
//     have, blob, manifest or done. The node answers each with kind 2.
//   - kind 4 (KindChunk) follows a blob or manifest Step: ordinary bulk
//     chunks (ChunkSize), bound to that Step's digest, with no per-chunk
//     answer; the node answers the whole body once, after the last chunk.
//
// The client does not close its side until it is done, unlike ImageContent.
const RegistryPush Purpose = 29

// OpenRegistryPushStream opens the one duplex stream of a registry push.
func (s *Session) OpenRegistryPushStream(ctx context.Context) (Stream, error) {
	return s.openDedicatedStream(ctx)
}
