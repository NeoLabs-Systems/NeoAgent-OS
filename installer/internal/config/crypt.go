package config

import (
	"crypto/rand"
	"crypto/sha512"
	"fmt"
	"math/big"
)

// cryptAlphabet is the standard modular-crypt base64 alphabet used by glibc crypt(3).
const cryptAlphabet = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// HashPasswordSHA512 computes a glibc-compatible SHA-512 crypt ($6$) password hash
// in pure Go so Ubuntu autoinstall works identically on macOS, Linux, and Windows.
func HashPasswordSHA512(password string) (string, error) {
	salt, err := randomSalt(16)
	if err != nil {
		return "", err
	}
	return sha512Crypt([]byte(password), []byte(salt), 5000), nil
}

func randomSalt(n int) (string, error) {
	out := make([]byte, n)
	max := big.NewInt(int64(len(cryptAlphabet)))
	for i := range out {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		out[i] = cryptAlphabet[v.Int64()]
	}
	return string(out), nil
}

// sha512Crypt implements Ulrich Drepper's SHA-512 crypt specification ($6$).
func sha512Crypt(key, salt []byte, rounds int) string {
	if len(salt) > 16 {
		salt = salt[:16]
	}

	// Alternate sum B
	hb := sha512.New()
	hb.Write(key)
	hb.Write(salt)
	hb.Write(key)
	sumB := hb.Sum(nil)

	// Digest A
	ha := sha512.New()
	ha.Write(key)
	ha.Write(salt)
	for n := len(key); n > 64; n -= 64 {
		ha.Write(sumB)
	}
	ha.Write(sumB[:len(key)%64])
	for n := len(key); n > 0; n >>= 1 {
		if n&1 != 0 {
			ha.Write(sumB)
		} else {
			ha.Write(key)
		}
	}
	sumA := ha.Sum(nil)

	// DP sequence
	hdp := sha512.New()
	for range len(key) {
		hdp.Write(key)
	}
	dpSum := hdp.Sum(nil)
	pSeq := repeatBytes(dpSum, len(key))

	// DS sequence
	hds := sha512.New()
	for range 16 + int(sumA[0]) {
		hds.Write(salt)
	}
	dsSum := hds.Sum(nil)
	sSeq := repeatBytes(dsSum, len(salt))

	// Rounds
	c := sumA
	for i := range rounds {
		hc := sha512.New()
		if i&1 != 0 {
			hc.Write(pSeq)
		} else {
			hc.Write(c)
		}
		if i%3 != 0 {
			hc.Write(sSeq)
		}
		if i%7 != 0 {
			hc.Write(pSeq)
		}
		if i&1 != 0 {
			hc.Write(c)
		} else {
			hc.Write(pSeq)
		}
		c = hc.Sum(nil)
	}

	// Encode 64-byte digest in Drepper's specified byte order
	order := [][3]int{
		{0, 21, 42}, {22, 43, 1}, {44, 2, 23}, {3, 24, 45},
		{25, 46, 4}, {47, 5, 26}, {6, 27, 48}, {28, 49, 7},
		{50, 8, 29}, {9, 30, 51}, {31, 52, 10}, {53, 11, 32},
		{12, 33, 54}, {34, 55, 13}, {56, 14, 35}, {15, 36, 57},
		{37, 58, 16}, {59, 17, 38}, {18, 39, 60}, {40, 61, 19},
		{62, 20, 41},
	}
	var enc []byte
	for _, t := range order {
		enc = appendCrypt24(enc, c[t[0]], c[t[1]], c[t[2]], 4)
	}
	enc = appendCrypt24(enc, 0, 0, c[63], 2)

	return fmt.Sprintf("$6$%s$%s", string(salt), string(enc))
}

func repeatBytes(src []byte, n int) []byte {
	out := make([]byte, 0, n)
	for len(out)+len(src) <= n {
		out = append(out, src...)
	}
	if rem := n - len(out); rem > 0 {
		out = append(out, src[:rem]...)
	}
	return out
}

func appendCrypt24(dst []byte, b2, b1, b0 byte, count int) []byte {
	w := (uint32(b2) << 16) | (uint32(b1) << 8) | uint32(b0)
	for range count {
		dst = append(dst, cryptAlphabet[w&0x3f])
		w >>= 6
	}
	return dst
}
