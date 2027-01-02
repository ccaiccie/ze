// Design: docs/architecture/behavior/peer-lifecycle.md -- a connection that arrives while its peer is being replaced
// RFC: standards/rfc/short/rfc4271.md -- Section 8.2.1, a state machine for each incoming connection
// Related: reactor_connection.go -- routeInbound, which waits here before it attributes a connection
// Related: reactor_dynamic.go -- tryCreateDynamicPeerEligible, which creates no member at an address being replaced
// Related: reactor_api.go -- reconcilePeersJournaled, which removes every changed peer before it adds one
// Related: operation.go -- the modify-peer operation, which removes one peer and adds it again
// Related: peer_replacement_password.go -- a connection accepted under another TCP-MD5 password than the new peer's

package reactor

import (
	"net/netip"
)

// peerReplacement is one configured peer between the removal of its old Peer
// and the addition of the new one. The neighbor is configured all that time,
// and no entry of r.peers says so. Its fields are guarded by r.mu.
type peerReplacement struct {
	address netip.Addr
	// leaving is the Peer that held the address when the replacement began, or
	// nil when none did. It reports a connection refused during the wait, and
	// its password is the one the listening sockets have until the new Peer is
	// added (leftPasswordLocked, listenSettingsLocked).
	leaving *Peer
	// done is closed by endPeerReplacement, once a Peer holds the address again.
	done chan struct{}
	// newest is the arrival number of the one connection that waits, and
	// superseded is closed when a later arrival takes its place. They are zero
	// and nil until a connection waits.
	newest     uint64
	superseded chan struct{}
}

// inboundWait is what one waiting connection waits for.
type inboundWait struct {
	leaving *Peer
	// done is closed when the replacement ends.
	done <-chan struct{}
	// superseded is closed when a connection that arrived later waits instead.
	superseded <-chan struct{}
	// stopped is closed when the reactor stops. It is nil for a reactor that
	// never started.
	stopped <-chan struct{}
}

// beginPeerReplacement records that the peer at key's address is about to be
// removed and that a peer is then added under key. The caller MUST call it
// before the removal, MUST call endPeerReplacement with the same key once a
// peer holds the address again, after a rollback too, and MUST NOT hold r.mu.
// It reports false when key's replacement was already in progress: whoever
// began that one ends it.
func (r *Reactor) beginPeerReplacement(key netip.AddrPort) bool {
	return r.beginPeerReplacementInInstance("", key)
}

func (r *Reactor) beginPeerReplacementInInstance(instance string, key netip.AddrPort) bool {
	inst := canonicalInstance(instance)
	r.mu.Lock()
	defer r.mu.Unlock()
	repls := r.replacementsLocked(inst)
	if _, exists := repls[key]; exists {
		return false
	}
	if repls == nil {
		repls = make(map[netip.AddrPort]*peerReplacement)
		r.setReplacementsLocked(inst, repls)
	}
	replacement := &peerReplacement{address: key.Addr(), done: make(chan struct{})}
	if leaving, held := r.findPeerByAddrInInstance(inst, key.Addr()); held {
		replacement.leaving = leaving
	}
	repls[key] = replacement
	return true
}

// endPeerReplacement lets the connection that waited for key's peer in the
// default instance go on.
func (r *Reactor) endPeerReplacement(key netip.AddrPort) {
	r.endPeerReplacementInInstance("", key)
}

func (r *Reactor) endPeerReplacementInInstance(instance string, key netip.AddrPort) {
	inst := canonicalInstance(instance)
	r.mu.Lock()
	defer r.mu.Unlock()
	repls := r.replacementsLocked(inst)
	replacement, exists := repls[key]
	if !exists {
		return
	}
	delete(repls, key)
	r.settleListenersInInstanceLocked(inst, replacement)
	close(replacement.done)
}

// replacementForLocked returns the replacement in progress for the peer at
// source in the default instance, or nil. The caller MUST hold r.mu.
func (r *Reactor) replacementForLocked(source netip.Addr) *peerReplacement {
	return r.replacementForInInstanceLocked("", source)
}

func (r *Reactor) replacementForInInstanceLocked(instance string, source netip.Addr) *peerReplacement {
	for _, replacement := range r.replacementsLocked(instance) {
		if sameTransportAddress(replacement.address, source) {
			return replacement
		}
		if replacement.leaving == nil {
			continue
		}
		if peerIsAt(replacement.leaving.Settings(), source) {
			return replacement
		}
	}
	return nil
}

// peerBeingReplaced reports whether the peer at source in the default instance
// is being replaced. The caller MUST NOT hold r.mu.
func (r *Reactor) peerBeingReplaced(source netip.Addr) bool {
	return r.peerBeingReplacedInInstance("", source)
}

func (r *Reactor) peerBeingReplacedInInstance(instance string, source netip.Addr) bool {
	return r.hasPeerReplacementBy(func() *peerReplacement {
		return r.replacementForInInstanceLocked(instance, source)
	})
}

// hasPeerReplacementBy reports whether find locates an active replacement under
// r.mu. The caller MUST NOT hold r.mu.
func (r *Reactor) hasPeerReplacementBy(find func() *peerReplacement) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return find() != nil
}

// replacementForListenerInInstanceLocked returns the replacement a connection
// arriving on the listener bound to listenerAddr:port in instance from source
// should wait for, or nil. When source itself names a replaced peer, that
// replacement wins. Otherwise a non-default listener with a single passive
// claimant being replaced (and no active peer or dynamic group sharing that
// socket) answers that leaving peer's replacement when its TCP-MD5 settings
// cover source. The caller MUST hold r.mu.
func (r *Reactor) replacementForListenerInInstanceLocked(instance string, source, listenerAddr netip.Addr, port int) *peerReplacement {
	inst := canonicalInstance(instance)
	if repl := r.replacementForInInstanceLocked(inst, source); repl != nil {
		return repl
	}
	if port == DefaultBGPPort {
		return nil
	}
	if r.hasWildcardDynamicGroupOnPortInInstance(inst, port) {
		return nil
	}
	repls := r.replacementsLocked(inst)
	if len(repls) == 0 {
		return nil
	}
	binding := r.listenerBindingForAddressPortInInstance(inst, listenerAddr, port)
	if binding.declarationErr != nil {
		return nil
	}
	for _, dg := range r.dynamicGroupsLocked(inst) {
		claims, uncertain := r.listenerBindingClaimsPeerLocked(binding, dg.Settings)
		if uncertain {
			return nil
		}
		if claims {
			return nil
		}
	}
	for key, peer := range r.peerMapLocked(inst) {
		if _, replacing := repls[key]; replacing {
			continue
		}
		claims, uncertain := r.listenerBindingClaimsPeerLocked(binding, peer.Settings())
		if uncertain {
			return nil
		}
		if claims {
			return nil
		}
	}
	count := 0
	var only *peerReplacement
	for _, replacement := range repls {
		if replacement.leaving == nil {
			continue
		}
		claims, uncertain := r.listenerBindingClaimsPeerLocked(binding, replacement.leaving.Settings())
		if uncertain {
			return nil
		}
		if !claims {
			continue
		}
		count++
		only = replacement
	}
	if count != 1 {
		return nil
	}
	if !passwordCoversSource(only.leaving.Settings(), source) {
		return nil
	}
	return only
}

// listenerBindingClaimsPeerLocked reports whether a passive peer with
// settings s claims the listening socket represented by binding. The caller
// MUST hold r.mu.
func (r *Reactor) listenerBindingClaimsPeerLocked(binding listenerBinding, s *PeerSettings) (claims, uncertain bool) {
	if s == nil {
		return false, false
	}
	if !s.LocalAddress.IsValid() {
		return false, false
	}
	if !s.Connection.IsPassive() {
		return false, false
	}
	if r.peerListenPort(s) != binding.port {
		return false, false
	}
	match := binding.matches(r, s.LocalAddress)
	if match == transportAddressUnknown {
		return false, true
	}
	return match == transportAddressSame, false
}

// joinPeerReplacement makes the connection numbered arrival the one that waits
// for the peer at source in the default instance, in place of an earlier one.
func (r *Reactor) joinPeerReplacement(source netip.Addr, arrival uint64) (inboundWait, bool) {
	return r.joinPeerReplacementInInstance("", source, arrival)
}

func (r *Reactor) joinPeerReplacementInInstance(instance string, source netip.Addr, arrival uint64) (inboundWait, bool) {
	return r.joinPeerReplacementBy(func() *peerReplacement {
		return r.replacementForInInstanceLocked(instance, source)
	}, arrival)
}

func (r *Reactor) joinPeerReplacementBy(find func() *peerReplacement, arrival uint64) (inboundWait, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	replacement := find()
	if replacement == nil {
		return inboundWait{}, false
	}
	superseded := make(chan struct{})
	if arrival < replacement.newest {
		close(superseded)
	} else {
		if replacement.superseded != nil {
			close(replacement.superseded)
		}
		replacement.newest = arrival
		replacement.superseded = superseded
	}
	wait := inboundWait{leaving: replacement.leaving, done: replacement.done, superseded: superseded}
	if r.ctx != nil {
		wait.stopped = r.ctx.Done()
	}
	return wait, true
}

// awaitPeerReplacement holds an accepted connection while the peer at source
// in the default instance is being replaced.
func (r *Reactor) awaitPeerReplacement(source netip.Addr, arrival uint64) (*Peer, inboundOutcome) {
	return r.awaitPeerReplacementInInstance("", source, arrival)
}

func (r *Reactor) awaitPeerReplacementInInstance(instance string, source netip.Addr, arrival uint64) (*Peer, inboundOutcome) {
	return r.awaitPeerReplacementBy(func() *peerReplacement {
		return r.replacementForInInstanceLocked(instance, source)
	}, arrival)
}

func (r *Reactor) awaitPeerReplacementBy(find func() *peerReplacement, arrival uint64) (*Peer, inboundOutcome) {
	if !r.hasPeerReplacementBy(find) {
		return nil, inboundKept
	}
	wait, waits := r.joinPeerReplacementBy(find, arrival)
	if !waits {
		return nil, inboundKept
	}
	select {
	case <-wait.superseded:
	case <-wait.done:
	case <-wait.stopped:
	}
	// The replacement can end before this goroutine runs again. A connection
	// that was superseded first stays refused, or it would reach the new peer
	// beside the later one, in no order.
	select {
	case <-wait.superseded:
		return wait.leaving, inboundRefusedSuperseded
	default:
		return nil, inboundKept
	}
}
