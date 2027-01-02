package engine

import (
	"testing"

	"github.com/ze-software/ze/internal/core/clock"
)

func TestDiscriminatorsRandomizedAndUnique(t *testing.T) {
	d := NewDiscriminators()
	l := NewLoop(&captureTransport{}, clock.RealClock{})
	seen := make(map[uint32]bool, 32)
	sequential := true
	for i := range uint32(32) {
		n, err := d.take(l)
		if err != nil {
			t.Fatalf("take(%d): %v", i, err)
		}
		if n == 0 {
			t.Fatal("allocated zero discriminator")
		}
		if seen[n] {
			t.Fatalf("duplicate discriminator %d", n)
		}
		seen[n] = true
		if n != i+1 {
			sequential = false
		}
	}
	if sequential {
		t.Fatal("discriminators started sequentially at 1..32; want randomized allocation")
	}
}
