// RFC: standards/rfc/short/rfc5880.md -- the local discriminator of a session (Section 6.3)
// Design: docs/architecture/bfd.md -- discriminator allocation
// Related: engine.go -- EnsureSession takes a number, removeEntryLocked and Stop give it back

package engine

import (
	"math/rand/v2"
	"sync"
)

// Discriminators gives each session of this router its local discriminator. All loops of a
// router MUST share one (Loop.SetDiscriminators): a number is then in use once, whatever
// instance and hop mode its session runs in.
//
// Its lock is a leaf. A loop takes it while it holds Loop.mu, and nothing is locked under it.
// Safe for concurrent use.
type Discriminators struct {
	mu   sync.Mutex
	next uint32
	// lastNext and sequential distinguish test-injected next values from the
	// randomized production stream.
	lastNext   uint32
	sequential bool
	// owners holds the loop of each number in use. A client can release its session after
	// its loop was stopped, when the number can belong to a session of another loop.
	owners map[uint32]*Loop
}

// NewDiscriminators answers an allocator with every number free.
func NewDiscriminators() *Discriminators {
	start := rand.Uint32() //nolint:gosec // RFC 5880 §6.8.1 random initial discriminator
	if start == 0 {
		start = 1
	}
	return &Discriminators{next: start, lastNext: start, owners: make(map[uint32]*Loop)}
}

// take gives owner the next free number, or answers ErrDiscriminatorSpaceExhausted when all
// 2^32-1 of them are in use.
//
// In normal operation, each allocation picks a random nonzero starting point (RFC 5880
// Section 6.8.1) and probes linearly on collision. When a caller explicitly overrides next,
// sequential probing resumes from that starting point.
func (d *Discriminators) take(owner *Loop) (uint32, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.sequential {
		if d.next == d.lastNext {
			d.next = rand.Uint32() //nolint:gosec // RFC 5880 §6.8.1 discriminator randomization
		} else {
			d.sequential = true
		}
	}
	// The bound is the size of the space: the walk ends when every number is in use.
	const maxAttempts = 1 << 32
	for range maxAttempts {
		number := d.next
		d.next++
		// RFC 5880 Section 6.8.1: "It MUST be unique across all BFD sessions on this
		// system, and nonzero."
		if number == 0 {
			continue
		}
		// RFC 5880 Section 6.3: "Each system MUST choose an opaque discriminator value
		// that identifies each session, and which MUST be unique among all BFD sessions
		// on the system."
		if _, taken := d.owners[number]; taken {
			continue
		}
		d.owners[number] = owner
		d.lastNext = d.next
		return number, nil
	}
	return 0, ErrDiscriminatorSpaceExhausted
}

// giveBack frees number when owner still has it. A session that its last client released
// keeps its number until it is removed, because its peer still sends to it.
func (d *Discriminators) giveBack(owner *Loop, number uint32) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.owners[number] == owner {
		delete(d.owners, number)
	}
}
