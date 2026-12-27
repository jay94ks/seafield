// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"hash"
)

// A locked key file is a standard PKCS#8 EncryptedPrivateKeyInfo: PBES2 with
// PBKDF2 and AES-CBC, as `openssl pkcs8 -topk8 -v2 aes-256-cbc` writes it.
// The round count stays within these limits, so a file cannot make the
// reader compute without end.
const (
	minLockRounds = 1000
	maxLockRounds = 10_000_000
)

var (
	ErrKeyPassphrase = errors.New("wrong passphrase for the locked key")
	ErrKeyLocking    = errors.New("the key is locked in a way this command cannot open")
)

var (
	oidPBES2  = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 13}
	oidPBKDF2 = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 12}
	oidPRF    = []struct {
		oid asn1.ObjectIdentifier
		new func() hash.Hash
	}{
		{asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 7}, sha1.New},
		{asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 9}, sha256.New},
		{asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 11}, sha512.New},
	}
	oidAES = []struct {
		oid  asn1.ObjectIdentifier
		size int
	}{
		{asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 2}, 16},
		{asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 22}, 24},
		{asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 42}, 32},
	}
)

type lockedKey struct {
	Algorithm pkix.AlgorithmIdentifier
	Data      []byte
}

type pbes2Params struct {
	KDF    pkix.AlgorithmIdentifier
	Cipher pkix.AlgorithmIdentifier
}

type pbkdf2Params struct {
	Salt   []byte
	Rounds int
	Length int                      `asn1:"optional"`
	PRF    pkix.AlgorithmIdentifier `asn1:"optional"`
}

func unmarshalAll(der []byte, v any) error {
	rest, err := asn1.Unmarshal(der, v)
	if err != nil || len(rest) != 0 {
		return ErrKeyLocking
	}
	return nil
}

// unlockPKCS8 returns the PKCS#8 bytes inside a locked key.
func unlockPKCS8(der, passphrase []byte) ([]byte, error) {
	var k lockedKey
	var p pbes2Params
	var kdf pbkdf2Params
	if err := unmarshalAll(der, &k); err != nil || !k.Algorithm.Algorithm.Equal(oidPBES2) {
		return nil, ErrKeyLocking
	}
	if err := unmarshalAll(k.Algorithm.Parameters.FullBytes, &p); err != nil || !p.KDF.Algorithm.Equal(oidPBKDF2) {
		return nil, ErrKeyLocking
	}
	if err := unmarshalAll(p.KDF.Parameters.FullBytes, &kdf); err != nil || kdf.Rounds < minLockRounds || kdf.Rounds > maxLockRounds || len(kdf.Salt) == 0 || len(kdf.Salt) > 64 {
		return nil, ErrKeyLocking
	}
	prf := sha1.New // the format's default
	if len(kdf.PRF.Algorithm) != 0 {
		prf = nil
		for _, x := range oidPRF {
			if x.oid.Equal(kdf.PRF.Algorithm) {
				prf = x.new
			}
		}
	}
	size := 0
	for _, x := range oidAES {
		if x.oid.Equal(p.Cipher.Algorithm) {
			size = x.size
		}
	}
	var iv []byte
	if prf == nil || size == 0 || (kdf.Length != 0 && kdf.Length != size) || unmarshalAll(p.Cipher.Parameters.FullBytes, &iv) != nil || len(iv) != aes.BlockSize || len(k.Data) == 0 || len(k.Data)%aes.BlockSize != 0 {
		return nil, ErrKeyLocking
	}
	key, err := pbkdf2.Key(prf, string(passphrase), kdf.Salt, kdf.Rounds, size)
	if err != nil {
		return nil, ErrKeyLocking
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrKeyLocking
	}
	out := make([]byte, len(k.Data))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, k.Data)
	pad := int(out[len(out)-1])
	if pad < 1 || pad > aes.BlockSize {
		clear(out)
		return nil, ErrKeyPassphrase
	}
	for _, b := range out[len(out)-pad:] {
		if int(b) != pad {
			clear(out)
			return nil, ErrKeyPassphrase
		}
	}
	return out[:len(out)-pad], nil
}
