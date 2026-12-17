package jijiu

import (
	"crypto/aes"
	"encoding/base64"
)

// aesKey is the AES-128 key embedded in the platform's front end (base.js).
var aesKey = []byte("B5B40C6EF9B9187D")

// EncryptPassword encrypts a login credential the way the platform expects:
// AES-128-ECB with PKCS#7 padding, base64-encoded.
func EncryptPassword(plain string) string {
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		panic(err) // aesKey is always 16 bytes
	}
	bs := block.BlockSize()
	pad := bs - len(plain)%bs
	padded := make([]byte, len(plain)+pad)
	copy(padded, plain)
	for i := len(plain); i < len(padded); i++ {
		padded[i] = byte(pad)
	}
	out := make([]byte, len(padded))
	for i := 0; i < len(padded); i += bs {
		block.Encrypt(out[i:i+bs], padded[i:i+bs])
	}
	return base64.StdEncoding.EncodeToString(out)
}
