package proof

import (
	"crypto/aes"
	"crypto/cipher"
	"fmt"
	"testing"
)

// What encrypting the stored rows would add: the cipher alone.
func BenchmarkSeal(b *testing.B) {
	block, _ := aes.NewCipher(make([]byte, 32))
	gcm, _ := cipher.NewGCMWithRandomNonce(block)
	for _, size := range []int{500, 3_000, 4_000_000} {
		plain := make([]byte, size)
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			for b.Loop() {
				if _, err := gcm.Open(nil, nil, gcm.Seal(nil, nil, plain, nil), nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
