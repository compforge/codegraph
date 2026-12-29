package identity

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
)

// Encoder encodes one key. Each domain defines a fixed order and type for
// its fields. Append methods can reuse the underlying storage.
// Use the returned encoder for subsequent fields.
type Encoder struct{ buf []byte }

// NewEncoder starts a key with a domain separating it from other key types.
func NewEncoder(domain string) Encoder {
	e := Encoder{buf: make([]byte, 0, 512)}
	return e.AppendString(domain)
}

// AppendString appends the byte length followed by the original bytes.
func (e Encoder) AppendString(s string) Encoder {
	e.buf = binary.AppendUvarint(e.buf, uint64(len(s)))
	e.buf = append(e.buf, s...)
	return e
}

// AppendInt appends a signed variable-length integer.
func (e Encoder) AppendInt(n int) Encoder {
	e.buf = binary.AppendVarint(e.buf, int64(n))
	return e
}

// Key freezes the exact field encoding as a comparable binary string.
// It may contain arbitrary bytes. Use Sum when a printable ID is needed.
func (e Encoder) Key() string { return string(e.buf) }

// Sum returns prefix followed by the lowercase SHA-256 digest of the key.
func (e Encoder) Sum(prefix string) string {
	sum := sha256.Sum256(e.buf)
	// Reserve space for common prefixes. Longer prefixes grow normally.
	var out [16 + sha256.Size*2]byte
	buf := append(out[:0], prefix...)
	return string(hex.AppendEncode(buf, sum[:]))
}
