// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
)

// A compat token (access.CompatToken) is CompatTokenPrefix followed by the
// unpadded base64url of 32 random bytes. The client that asks for one makes
// it (NewCompatToken, crypto/rand only) and shows it once; only its digest
// travels (access.Credential.TokenDigest).
const compatTokenSecret = 32

var compatTokenLength = len(CompatTokenPrefix) + base64.RawURLEncoding.EncodedLen(compatTokenSecret)

// NewCompatToken makes a token and its digest. It fails rather than use a
// weaker source when the system has no randomness.
func NewCompatToken() (token []byte, digest string, err error) {
	secret := make([]byte, compatTokenSecret)
	defer clear(secret)
	if _, err = rand.Read(secret); err != nil {
		return nil, "", err
	}
	token = make([]byte, compatTokenLength)
	copy(token, CompatTokenPrefix)
	base64.RawURLEncoding.Encode(token[len(CompatTokenPrefix):], secret)
	digest, _ = CompatTokenDigest(token)
	return token, digest, nil
}

// CompatTokenDigest is the lowercase hex SHA-256 of a token's 32 secret
// bytes, or false when token does not have a compat token's shape.
func CompatTokenDigest(token []byte) (string, bool) {
	if len(token) != compatTokenLength || !bytes.HasPrefix(token, []byte(CompatTokenPrefix)) {
		return "", false
	}
	secret := make([]byte, compatTokenSecret)
	defer clear(secret)
	n, err := base64.RawURLEncoding.Strict().Decode(secret, token[len(CompatTokenPrefix):])
	if err != nil || n != compatTokenSecret {
		return "", false
	}
	sum := sha256.Sum256(secret)
	return hex.EncodeToString(sum[:]), true
}
