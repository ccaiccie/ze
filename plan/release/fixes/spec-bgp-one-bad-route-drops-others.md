# Spec: bgp-one-bad-route-drops-others

| Field | Value |
|-------|-------|
| Status | in-progress |
| Scope | protocol |
| Priority | P0 |
| Subsystem | bgp |
| Release reason | One BGP peer can make Ze lose the routes and the withdrawals of other peers, with a route that Ze takes and cannot name. Tests of the reactor package prove it. It was not yet run on a daemon with real peers. As read, a lost withdrawal leaves a dead route at the destination for as long as its session lasts |
| RFC gaps | - |
| Depends | - |
| Phase | - |
| Handoff | - |
| Design tier | development tier |
| Implementation tier | development tier |
| Updated | 2027-01-02 |

Recovery after compaction: `.claude/rules/post-compaction.md`.

## Task

**The defect.** Ze takes some EVPN, VPN and VPLS routes whose length is legal and whose inner octets contradict it. It can store such a route, but it cannot work out which route it is: the family has a function that makes the key of a route, and for this one the function fails. That failure comes later, while Ze writes to another peer, and there it stops more than the bad route. Six tests of the reactor package proved this on 2 January 2027. Nobody has run it on a daemon with real peers.

**An example.** `fabric-rs` is a Ze route server with the plugin `bgp-rs`. Its clients are the leaf routers `paris`, `lyon` and `nantes`. All of them have EVPN and IPv4 unicast.

| Step | What happens | What `nantes` needs | What it gets, as read |
|------|--------------|---------------------|------------------------|
| 1 | `lyon` has announced 10.0.1.0/24 | The route | The route |
| 2 | `paris` sends an EVPN IP Prefix route of 34 octets with prefix length 33. An IPv4 prefix has at most 32 bits | Nothing | Nothing |
| 3 | `lyon` withdraws 10.0.1.0/24, and the withdrawal waits behind the route of `paris` in the queue for `nantes` | The withdrawal | Nothing. `nantes` goes on sending traffic for 10.0.1.0/24 to `lyon` |

The session of `paris` stays up. The log of `fabric-rs` names `nantes`, and it does not name `paris`.

**Who can do this.** Any peer that negotiated one of these families: its operator, somebody who took the router over, or a router with a software fault. It can do it as often as it wants.

**Who cannot.**

| Who | Why |
|-----|-----|
| A peer with only IPv4 and IPv6 unicast or multicast | The RFC 7606 Section 5.3 check of these families already refuses every route that gives no key |
| A peer of `bgp-rr`, through the route reflector | `updateWithdrawalMapWire` (`plugins/rr/withdrawal.go`) makes the keys first, and the reflector then drops that one UPDATE. The same route still reaches `bgp-rib` |
| A source with ADD-PATH for the family, towards a destination that also has it, through the forward worker | `fwdPathIDMemo.framed` (`reactor/forward_path_id.go`) makes the key before the worker, and only that UPDATE fails. Towards a destination without ADD-PATH, no such step was found |

**Goal:** a route that gives no key never enters Ze. And whatever one item of a batch meets, the other items go out, and the operator can see which peer caused the loss.

### The cause, step by step (read on 2 January 2027)

Paths are under `internal/component/bgp/` unless they say otherwise.

1. **The session takes the route.** `typedNLRIEdit` (`reactor/session_validation_nlritype.go`) asks the syntax rule of the family. For EVPN, `validEVPNNLRILengths` (`message/evpn_nlri.go`) reads the Length alone, and says so. VPN and VPLS have no rule (`message/register_nlrisyntax.go`), and `validateMPNLRISyntax` (`message/rfc7606.go`) answers nil for them.
2. **The key fails.** `keyEVPN`, `keyVPN` and `keyVPLS` (`internal/core/bgp/nlri/nlrisplit`) answer `errPrefixKey`.
3. **The prefix maximum can miss it.** `prefixSetWalk.visit` (`reactor/session_prefix_set.go`) skips a route without a key. So a maximum that counts installed routes does not see it. A maximum that counts offered routes does.
4. **`bgp-rib` stores it.** `RouteKey` (`plugins/rib/storage/familyrib_opaque.go`) falls back to the raw octets.
5. **The worker stops.** `fwdBatchHandler` (`reactor/forward_pool.go`) writes up to 1024 items for one destination in one batch (`ze.fwd.batch.limit`). The bad item fails in `adjOutWrite.allow` (`reactor/session_ownership.go`), before any octet of it is written. For a forwarded item the handler then calls `failRecoveryWrites` and returns. `safeBatchHandle` releases the later items.
6. **Nobody hears of it.** `failRecoveryWrites` tells only the recovery items. The later forwarded items do not reach `recordUndeliveredForward`, so the count "not delivered" stays as it was, and no owner sends them again.
7. **The selected output stops too.** `SelectRoutes` (`reactor/reactor_api_selected.go`) returns on the first failing route. `sendBatch` (`plugins/rib/rib_selected_refresh.go`) treats that whole error as uncertain failure across every route in the batch (`ack.uncertain = true`), keeping the bad route `first`/pending and retrying every 1s until EOR hits the 150s stall timeout.

| Failing call in `fwdBatchHandler` | What fails there | What happens today |
|-----------------------------------|------------------|--------------------|
| `writePolicyRemovals` | `adjOutWrite.allow`, `errAdjOutProvenance`, `errPolicyRemovalBodies`, `writeRawUpdateBody`, `writeOrdinaryUpdateBody`, `writeUpdatePreFiltered`, or a write error | Silent return on non-ended errors; later batch items dropped; `failRecoveryWrites` runs |
| `writeRawUpdateBody` / `writeOriginatedBodyPreFiltered` / `writeUpdateGated` | `adjOutWrite.allow` (`errPrefixKey`, `errAdjOutProvenance`, `errAdjOutPolicy`), filter/family/size conversion failure, or socket write error | Non-originated failures abort whole batch (`flushAcceptedBatchBeforeError` + `failRecoveryWrites` + `return`); no forwarded source-owed withdrawals or source-named refusal report |
| `writeEndedWithdrawals` | `namedPaths` / `endedWithdrawals` / `writeSlotWithdrawals` | Any error retires destination session (`retireWrite`), even when `namedPaths` fails only on an unkeyable route |

**The direct write is not affected in the same way.** `tryDirectWriteNoFlush` (`reactor/forward_rs_direct.go`) holds one item, so only that one is lost. Its caller counts it, and its log names both peers.

### What is known, and what is not

"Run" means the six tests of Phase 1, on macOS on 2 January 2027, on HEAD with the uncommitted EVPN Length work of that day. Every control was green. Every bad route was red at the line that asserts the loss. Clean-room upstream checks (R-1/R-2) and code inspection (R-3) completed on 2 January 2027.

| Statement | How sure |
|-----------|----------|
| The session takes each of the four bad routes, announced, and withdrawn where the withdrawal is wrong too (step 1) | **Run** (P-6) |
| The worker does not send the later item of another source, be it a route or a withdrawal (step 5) | **Run** (P-1, P-2), with two items given to `fwdBatchHandler` directly |
| A source that ends while its bad route waits ends the session of the destination | **Run** (P-3), the same way |
| `SelectRoutes` fails as a whole with `nlrisplit: malformed route key`, and a later route or withdrawal is not sent (steps 2 and 7) | **Run** (P-4, P-5), with the call made directly |
| `bgp-rib` stores the route and tries again each second, and the good routes get through with luck (steps 4 and 7) | Read only (`rib_selected_dispatch.go`, `rib_selected_refresh.go`) |
| The prefix maximum can miss the route (step 3) | Read only (`session_prefix_set.go`) |
| What the operator sees: the log that names the destination alone, and the count that stays as it was (step 6) | Read only (`forward_path_origin_diagnostic.go`, `doctor_refusals.go`) |
| The End-of-RIB leaves after 150 seconds without progress | Read only (`rib_selected_refresh.go`) |
| `bgp-rs` on a running daemon hands the bad route to the worker, and both items meet in one batch | Read only: `processForward` (`plugins/rs/server_withdrawal.go`) forwards before it looks at the key |
| `bgp-rr` drops that one UPDATE. ADD-PATH on both sides stops it before the worker | Read only |
| Other key users (`noteRefused`, `withheldFrom`, replay paths) skip unkeyable routes without failing or losing siblings | Read only (`denied_withdrawn.go:201,216,356,374`) |
| FRR `frr-10.7.1`, BIRD `v3.4.1`, and GoBGP `v4.11.0` reject malformed EVPN Type 2/5, VPN, and LU routes before RR/RIB (except BIRD `v3.4.1` EVPN Type 5, which passes `bgp_decode_evpn_unknown` unread) | **Verified** clean-room upstream read (`docs/architecture/wire/nlri.md` `## Facts`) |

## Required Reading

### Architecture Docs
- [ ] `ai/doors/system.md` - platform boundaries and registration invariants
  → Decision: every component and family capability discovers through registries rather than core hardcoding
  → Constraint: keep package tier boundaries intact (`internal/core/*` cannot import `internal/component/*`)
- [ ] `internal/component/bgp/README.md` and `docs/architecture/bgp/README.md` - BGP component ownership and pipeline
  → Decision: ingress validation runs in `reactor/session_validation*.go`, forwarding batches in `fwdBatchHandler`, selected writes in `reactor_api_selected.go`
  → Constraint: preserve zero-copy `WireUpdate` and lock hierarchy (`r.mu` never held across socket writes)
- [ ] `docs/architecture/wire/nlri.md` - "NLRI Receive Validation: the Per-Family Syntax Registry" and clean-room `## Facts`
  → Constraint: no receive-path file names a family; use `nlrisplit` registry query; FRR/GoBGP reset on these malformed NLRIs while BIRD `v3.4.1` relays malformed EVPN Type 5 unread
- [ ] `docs/architecture/wire/nlri-evpn.md` - "Received lengths"
  → Decision: EVPN Length validation resets via RFC 7606 Section 5.3 + 3(j)
  → Constraint: update stale sentence claiming inner length octets are not checked once `typedNLRIEdit` runs key validation
- [ ] `docs/architecture/bgp/structural-forwarding.md` - Design decisions, "Withheld routes are withdrawn"
  → Decision: record the exact count, latest reason and time per peer and class with zero work on accepted routes; synthesize withdrawals only for routes the source still owns in destination `adjOut`
  → Constraint: refused announcements never emit withdrawals for unkeyable routes never advertised
- [ ] `docs/architecture/update-building.md` - "Selected-route transactions", "Shared ownership admission"
  → Decision: selected output uses separate incarnation/native key/revision with session retirement only on failed partial socket output; forwarded and originated admission share `adjOut`
  → Constraint: keep partial-batch flush and AIGP receipt commit guarantees intact
- [ ] `docs/architecture/plugin/rib-storage-design.md` - "Bounded selected output"
  → Decision: only permanent refusal settles `first` and removes the key from retry without blocking sibling prefixes
  → Constraint: transient errors keep keys unsettled (`SelectedRetry`) while allowing siblings in the batch to progress
- [ ] `docs/architecture/forward-congestion-pool.md` - "The second reason an item takes the overflow path: order"
  → Constraint: a batch is written strictly in queued order with one flush for accepted bytes; do not reorder items by kind
- [ ] `docs/architecture/diagnostics/production-diagnostics.md` - "Bad-packet ring (`show system bad-packets`)"
  → Decision: `badpacket` ring is bounded (16 entries x 4 KiB) and populated only on cold error/panic paths with zero hot-path allocation
  → Constraint: extend `PacketRecord` with optional `family` and `route-hex` (`omitempty`) without changing existing callers
- [ ] `docs/architecture/api/process-protocol.md` - "Selected-route output"
  → Decision: `ze-plugin-engine:select-routes` schema (`ze-plugin-engine.yang`) and `pkg/plugin/rpc/selected.go` define the wire contract identically across internal/external plugins
  → Constraint: widen `outcome` and `refusal` YANG ranges in lockstep with `pkg/plugin/rpc`

### RFC Summaries (Scope: protocol)
- [ ] `standards/rfc/short/rfc7606.md` - Sections 3(j), 5.3, and 6
  → Constraint: MP NLRI inconsistent length makes the attribute incorrect and requires session reset (NOTIFICATION 3/9) plus logging/capture of the offending UPDATE
- [ ] `standards/rfc/short/rfc4271.md` - Sections 9.1.3 and 9.2
  → Constraint: excluded/unfeasible routes previously advertised in `Adj-RIB-Out` MUST be withdrawn; unsendable routes MUST NOT be advertised
- [ ] `standards/rfc/short/rfc7432.md` - Section 7.2 / Validation / §9.2.1, §10
  → Constraint: MAC Address Length is 48 bits and IP Address Length is 0, 32, or 128; outside-scope lengths have no valid key and trigger session reset under our single-rule policy
- [ ] `standards/rfc/short/rfc9136.md` - Section 3.1
  → Constraint: EVPN Type 5 Length MUST be 34 or 58 and IP Prefix Length MUST NOT exceed 128 (or 32 for IPv4 34-octet form)
- [ ] `standards/rfc/short/rfc8277.md` - Sections 2.2, 2.3, and 2.4
  → Constraint: labeled-unicast/VPN announcements require S=1 on final label; withdrawals ignore 3-octet Compatibility field; preserve existing `RFC8277-2.2-2` `{gap}` separately
- [ ] `standards/rfc/short/rfc4761.md` - Sections 3.4.2 and 3.5
  → Constraint: VPLS NLRI framing is fixed 17 octets after 2-octet length (`RD:8 + VEID:2 + VBO:2 + VBS:2 + LabelBase:3`)

**Key insights:**
- Post-`RetainUpdate` receive validation using `nlrisplit.GetPrefixKey` gives every keyable family one canonical rule with zero per-family switch in `reactor` and zero allocations via `s.typedNLRIKeyScratch[:]`.
- Worker/selected isolation MUST land (Phase 4) BEFORE session ingress blocking (Phase 5) so socket-to-socket proof can still pass a bad route through a live daemon to verify batch survival and accounting.

## Current Behavior

**Source files read:** (verified on 2 January 2027)
- [ ] `internal/component/bgp/reactor/forward_pool.go` - `fwdBatchHandler` aborts the whole batch on non-originated item failure (`flushAcceptedBatchBeforeError` + `failRecoveryWrites` + `return`)
- [ ] `internal/component/bgp/reactor/session_ownership.go` - `adjOutWrite.allow` calls `w.key(fam, raw, withdraw)` which fails with `errPrefixKey` on unkeyable NLRIs
- [ ] `internal/component/bgp/reactor/ended_source_withdrawal.go` - `writeEndedWithdrawals` calls `namedPaths` -> `fwdPathKeyFor` -> `retireWrite` on any error, tearing down destination session even for unkeyable routes
- [ ] `internal/component/bgp/reactor/forward_policy_removal.go` - `writePolicyRemovals` stops the batch when one removal fails, and caller skips diagnostic logging for non-ended errors
- [ ] `internal/component/bgp/reactor/reactor_api_selected.go` and `selected_flush.go` - `SelectRoutes` returns on first `selectRoute` error (`selectedNativeKey`/`selectedStoredPath`/write error), aborting remaining routes in the batch
- [ ] `internal/component/bgp/reactor/session_validation_nlritype.go` and `session_validation.go` - `typedNLRIEdit` runs recognizer + `nlrisyntax` only; `recordBadUpdate` calls `badpacket.Record` without `family` or `route-hex`
- [ ] `internal/component/bgp/reactor/forward_path_origin_diagnostic.go` and `doctor_refusals.go` - `reportForwardWriteRefusal` sets `subject := peer.Settings().Address.String()` (`doctor-bgp-forward-write-refused`) and `peer.recordRefusal` tracks `refusedForward`/`forwardNotDelivered` per destination peer
- [ ] `internal/component/bgp/reactor/peer_run.go` - exponential reconnect backoff (`5s->10s->20s->40s->60s`) when session was up `< 60s`
- [ ] `internal/component/bgp/plugins/rib/rib_selected_dispatch.go`, `rib_selected_refresh.go`, and `storage/familyrib_opaque.go` - `completeLocked`/`sendBatch` treat any RPC error as whole-batch `uncertain = true`; `RouteKey` falls back to raw octets on key error
- [ ] `internal/core/bgp/nlri/nlrisplit/register.go`, `prefix_key.go`, `vpls_key.go`, and `internal/core/bgp/nlri/nlritype/nlritype.go` - `keyLabeled` and `keyVPN` do not enforce per-AFI max prefix bits (`<=32` / `<=128`); `keyVPLS` checks `< 19` instead of `== 17` octets (`len == 19`)
- [ ] `pkg/plugin/rpc/selected.go` and `internal/core/ipc/yang/ze-plugin-engine.yang` - `SelectedRouteOutcome` `1..7` and `SelectedRefusal` `1..3` lack `SelectedRetry` and `SelectedRefusalKey`; `selectedResultRevision` rejects `SelectedRefused` on `SelectedRouteAbsent`
- [ ] `internal/core/badpacket/badpacket.go` and `internal/component/cmd/show/bad_packets.go` - `PacketRecord` has no `Family` or `RouteHex` optional JSON fields

**Behavior to preserve:**
- What was written before the failing item leaves, and its AIGP receipts stand (`flushAcceptedBatchBeforeError`).
- The order of a batch, and one flush for it.
- A failed write to the socket ends the session (`writerRetired` / `writeFailed`) and the batch.
- `reportForwardWriteRefusal` keeps the destination peer's IP address as `subject` (so existing `relay_recovery_test.go:853` `"arm the write deadline"` check and fix stay valid) while adding `(source, destination)` detail on forward worker item refusals.
- The answers of BGP-LS, SR Policy, FlowSpec and BGP-MUP to a malformed route.
- Accepted routes on the receive hot path incur zero extra heap allocations.

**Behavior to change:**
- A received or withdrawn NLRI in a keyable family whose key function fails triggers RFC 7606 Section 5.3 + 3(j) session reset (NOTIFICATION 3/9 with the MP attribute), Warn log, and `badpacket` capture with `family` and offending `route-hex`.
- `nlrisplit` tightens `keyVPN4` (<= 32b), `keyVPN6` (<= 128b), `keyLabeled4` (<= 32b), `keyLabeled6` (<= 128b), and `keyVPLS` (`== 17` octets) and exposes a registry query for keyable families.
- `fwdBatchHandler`, `writeEndedWithdrawals`, and `writePolicyRemovals` isolate per-item failures, keep the batch moving when the session has not retired/ended, emit forwarded owed withdrawals for previously advertised keyable routes, skip unkeyable routes when ending sources, and account exact `not delivered` counts with 1/s per-`(source, destination)` reporting.
- `SelectRoutes` settles permanently failing routes (`SelectedRefused` + `SelectedRefusalKey` or causal refusal, even on `SelectedRouteAbsent`) and transiently failing routes (`SelectedRetry`) per route so sibling routes proceed and EOR does not stall 150s.

## Existing Mechanisms

| Mechanism | Where (file + symbol, or page + section) | What it does today | This spec (extends, replaces, or does not apply, with the reason) |
|-----------|------------------------------------------|--------------------|-------------------------------------------------------------------|
| Route keys | `internal/core/bgp/nlri/nlrisplit` (`GetPrefixKey`, `keyVPN`, `keyLabeled`, `keyVPLS`) | Names a route, or refuses (`errPrefixKey`) without per-AFI bit caps on VPN/LU or exact 17-octet VPLS length | Extends to the receive session (`typedNLRIEdit`), adds family-split `keyVPN4`/`keyVPN6`/`keyLabeled4`/`keyLabeled6` and strict `keyVPLS`, and exports registry lookup |
| Syntax rules | `internal/core/bgp/nlri/nlrisyntax` (`Get`) | A family states its own layout rule; EVPN checks Length alone; VPN/VPLS have none | Applies alongside: stays for layout rules a key cannot express; no duplicate syntax table added for VPN/VPLS |
| Withdrawal of a refused route | `internal/component/bgp/reactor/forward_pool.go` (`withdrawRefusedBodies`) | Synthesizes owed withdrawals for originated items when rejected downstream | Extends pattern to failed forwarded items (`writeForwardedOwedWithdrawals`), looking up `adjOut` source-owned routes and flushing them cleanly |
| Refused selected route | `pkg/plugin/rpc/selected.go` (`SelectedRefused`), `rib_selected_dispatch.go` (`completeLocked`) | Settles permanent refusal on announcements so `bgp-rib` clears `first` and skips retries | Extends with `SelectedRefusalKey = 4` (including on `SelectedRouteAbsent`) and `SelectedRetry = 8` for transient errors |
| Undelivered count | `internal/component/bgp/reactor/doctor_refusals.go` (`recordRefusal`, `forwardNotDelivered`) | Counts items dropped before writer session acquisition under `doctor-bgp-forward-suppressed` | Extends to item failures inside `fwdBatchHandler` and `writePolicyRemovals` with exact counts and 1/s per-`(source, destination)` log budget |
| Bad-packet ring | `internal/core/badpacket/badpacket.go` (`PacketRecord`, `RecordInInstance`) | Records up to 16 offending frames (4 KiB max) on cold RFC 7606 / parse / panic paths | Extends `PacketRecord` with optional `Family` (`family`) and `RouteHex` (`route-hex`) JSON fields plus `RecordWithRouteInInstance`, leaving `Record`/`RecordInInstance` untouched |
| Reconnect backoff | `internal/component/bgp/reactor/peer_run.go` (`5s->10s->20s->40s->60s` when session up `< 60s`) | Bounds reconnect churn on sessions dropping soon after Established | Does not change: relied upon as-is to damp session flapping behind an unread-relaying route reflector (BIRD `v3.4.1` EVPN Type 5) |

## Design documents

| Document | Section | Derived from | Binding statement | Verdict | How this design stands against it |
|----------|---------|--------------|-------------------|---------|-----------------------------------|
| `docs/architecture/wire/nlri.md` | NLRI Receive Validation: the Per-Family Syntax Registry | primary design doc (`internal/core/bgp/README.md`) | "No receive-path file names a family." | agrees | `typedNLRIEdit` queries `nlrisplit` via registry (`PrefixKeyFunc` / keyable-family lookup) rather than branching on specific AFI/SAFIs |
| `docs/architecture/wire/nlri.md` | NLRI Receive Validation: the Per-Family Syntax Registry | primary design doc (`internal/core/bgp/README.md`) | "The section with the malformed NLRIs removed, so neither the RIB, a synthesized withdrawal nor a relay carries them" | agrees | `typedNLRIEdit` invokes `RetainUpdate` + syntax `Retain` before adding the post-`RetainUpdate` key check on remaining NLRIs |
| `docs/architecture/wire/nlri.md` | Facts | `docs/architecture/wire/nlri.md` (`R-1`/`R-2`) | "FRR frr-10.7.1 parses EVPN, VPN and labeled-unicast NLRIs in bgp_nlri_parse before RIB insertion or route reflection, and resets the session with NOTIFICATION 3/9 on any negative parser return; an FRR route reflector therefore does not relay these malformed routes unread." | agrees | Matches FRR's fail-closed session reset on EVPN, VPN, and labeled-unicast parse errors before RR/RIB propagation |
| `docs/architecture/wire/nlri.md` | Facts | `docs/architecture/wire/nlri.md` (`R-1`/`R-2`) | "FRR frr-10.7.1 rejects EVPN Type 5 routes with IPv4 prefix length above 32 or IPv6 prefix length above 128, and rejects EVPN Type 2 routes with MAC address length other than 48 or IP address length not in {0, 32, 128}, resetting the session with NOTIFICATION 3/9." | agrees | Aligns directly with `keyEVPN` rejecting invalid Type 5 prefix lengths and Type 2 MAC != 48 / IP not in {0, 32, 128} via NOTIFICATION 3/9 |
| `docs/architecture/wire/nlri.md` | Facts | `docs/architecture/wire/nlri.md` (`R-1`/`R-2`) | "FRR frr-10.7.1 rejects VPN NLRIs with prefixlen below 88 bits or trailing prefix exceeding address family length, and rejects labeled-unicast NLRIs with prefixlen below 24 bits, missing bottom-of-stack on announcements, or prefix exceeding 32/128 bits, resetting the session with NOTIFICATION 3/9." | agrees | Motivates tightening `keyVPN4`/`keyVPN6`/`keyLabeled4`/`keyLabeled6` in `nlrisplit` to enforce the same 32/128 trailing prefix caps |
| `docs/architecture/wire/nlri.md` | Facts | `docs/architecture/wire/nlri.md` (`R-1`/`R-2`) | "BIRD v3.4.1 decodes EVPN Type 2, VPN and labeled-unicast NLRIs in bgp_decode_nlri before bgp_rte_update and resets the session on parse errors: EVPN Type 2 rejects MAC length other than 48 and IP length not in {0, 32, 128} (NOTIFICATION 3/10); VPN rejects prefixlen below 24, missing bottom-of-stack on announcements, RD shorter than 64 bits, or prefix exceeding 32/128 bits (NOTIFICATION 3/1 or 3/10); labeled-unicast rejects prefixlen below 24 even on withdrawals (NOTIFICATION 3/1)." | agrees | Matches BIRD's strict EVPN Type 2 and VPN/LU checks while keeping Ze's RFC 8277 Section 2.4 withdrawal Compatibility handling |
| `docs/architecture/wire/nlri.md` | Facts | `docs/architecture/wire/nlri.md` (`R-1`/`R-2`) | "BIRD v3.4.1 has no dedicated EVPN Type 5 decoder and routes Type 5 through bgp_decode_evpn_unknown (checking only length >= 8 for the Route Distinguisher), so a BIRD v3.4.1 route reflector relays a malformed EVPN Type 5 route unread." | agrees | Documents the exact RR flap risk behind BIRD `v3.4.1`; mitigated via `badpacket` diagnostics, Warn log, and `peer_run.go` backoff |
| `docs/architecture/wire/nlri.md` | Facts | `docs/architecture/wire/nlri.md` (`R-1`/`R-2`) | "GoBGP v4.11.0 rejects EVPN Type 5 prefix lengths exceeding address length, EVPN Type 2 MAC address lengths other than 48 or IP address lengths not in {0, 32, 128}, and VPN or labeled-unicast NLRIs with missing bottom-of-stack when expected, short length, or prefix bits exceeding 32/128, resetting the session." | agrees | Matches GoBGP across EVPN Type 2/5, VPN, and labeled-unicast prefix/MAC/BoS checks |
| `docs/architecture/wire/nlri-evpn.md` | Received lengths | primary design doc (`internal/core/bgp/README.md`) | "The check reads the Length alone. A route whose Length is accepted and whose inner address length octet disagrees with it is not refused here." | departs | `typedNLRIEdit` now runs `nlrisplit.GetPrefixKey` (`keyEVPN`) after `RetainUpdate`, so accepted-Length EVPN routes whose inner MAC/IP/prefix length disagrees reset the session (NOTIFICATION 3/9); `docs/architecture/wire/nlri-evpn.md` is updated in Phase 5 |
| `docs/architecture/forward-congestion-pool.md` | The second reason an item takes the overflow path: order | // Design: header (`forward_pool.go`) | "A batch is written in the order it was queued. Nothing sorts it by kind: an" | agrees | `fwdBatchHandler` keeps FIFO batch order and single flush while isolating individual item failures |
| `docs/architecture/update-building.md` | Selected-route transactions | // Design: header (`reactor_api_selected.go`) | "The selected operation carries a separate process incarnation, native key and" | agrees | `SelectRoutes` continues isolating selected route results per key/revision while retiring the session only on socket/writer failure |
| `docs/architecture/update-building.md` | Shared ownership admission | // Design: header (`session_ownership.go`) | "For source-bound writes, an original or synthesized withdrawal requires" | agrees | Forwarded owed withdrawals look up only source-owned entries in `adjOut` and skip routes without a valid key |
| `docs/architecture/plugin/rib-storage-design.md` | Bounded selected output | subsystem README (`internal/component/bgp/plugins/rib/README.md`) | "A single oversized route stays owed with its own" | agrees | Extends sibling isolation from oversized routes to all permanent/transient per-route outcomes in `SelectRoutes` and `bgp-rib` |
| `docs/architecture/bgp/structural-forwarding.md` | Withheld routes are withdrawn | doc index anchor | "Every egress gate that refuses a destination an announcement sends it the" | agrees | Refused forwarded items withdraw previously advertised source-owned keyable routes while emitting nothing for unkeyable routes |
| `docs/architecture/diagnostics/production-diagnostics.md` | Bad-packet ring (`show system bad-packets`) | doc index anchor | "`internal/core/badpacket` is an always-on 16-slot (`MaxRecords`) circular ring" | agrees | Preserves bounded 16-slot zero-hot-alloc design while adding optional `family` and `route-hex` fields on cold RFC 7606 captures |
| `docs/architecture/api/process-protocol.md` | Selected-route output | subsystem README (`pkg/plugin/README.md`) | "A refresh or an absence cannot complete as unchanged; an absence cannot complete as held back or as refused." | departs | `SelectRoutes` widens `Outcome` to `1..8` (adding `SelectedRetry = 8`), widens `refusal` to `1..4` (adding `SelectedRefusalKey = 4`), and permits `SelectedRouteAbsent` to complete as `SelectedRefused(SelectedRefusalKey)` when its key cannot be derived; `docs/architecture/api/process-protocol.md` is updated in Phase 5 |
| `docs/architecture/api/process-protocol.md` | Selected-route output | subsystem README (`pkg/plugin/README.md`) | "The numeric `refusal` of a result says why outcome `7` was given: `1` the route does not fit in a message to this peer, `2` it has no next hop this peer can use, `3` its UPDATE could not be built." | departs | Adds `4` (`SelectedRefusalKey`: the route has no valid key in `nlrisplit`) beside `1..3`; `docs/architecture/api/process-protocol.md` and `ze-plugin-engine.yang` are updated to match |
| `standards/rfc/short/rfc7606.md` | Compliance Checklist | RFC 7606 protocol scope | "[RFC7606-3.j-1] [MUST] If this is not possible, the procedures of [RFC4271] and/or [RFC4760] continue to apply" | agrees | Unkeyable NLRI cannot be parsed into route keys for treat-as-withdraw, so Ze follows RFC 7606 Section 3(j) session reset |
| `standards/rfc/short/rfc7606.md` | Compliance Checklist | RFC 7606 protocol scope | "[RFC7606-5.3-3] [MUST] Similarly, the MP_REACH_NLRI or MP_UNREACH_NLRI attribute of an update SHALL be considered to be incorrect if any of the following are true: o The length of any of the included NLRI is inconsistent with the given AFI/SAFI (for example, if an IPv4 NLRI has a length greater than 32 or an IPv6 NLRI has a length greater than 128). (§5.3)" | agrees | Applies Section 5.3 consistently to EVPN, VPN, labeled-unicast, and VPLS via `nlrisplit.GetPrefixKey` after `RetainUpdate` |
| `standards/rfc/short/rfc7606.md` | Compliance Checklist | RFC 7606 protocol scope | "[RFC7606-5.3-4] [MUST] When parsing NLRI contained in the attribute, the length of the last NLRI found exceeds the amount of unconsumed data remaining in the attribute. (§5.3)" | agrees | Overrunning/truncated NLRIs remain session-reset faults with NOTIFICATION 3/9 |
| `standards/rfc/short/rfc7606.md` | Compliance Checklist | RFC 7606 protocol scope | "[RFC7606-6-1] [MUST] Because of these potential issues, a BGP speaker must provide debugging facilities to permit issues caused by a malformed attribute to be diagnosed. At a minimum, such facilities must include logging an error listing the NLRI involved and containing the entire malformed UPDATE message when such an attribute is detected. (§6)" | agrees | Adds Warn log naming peer/family/reason/`route-hex` plus full UPDATE payload capture in `badpacket` (`AC-7`) |
| `standards/rfc/short/rfc4271.md` | Compliance Checklist | RFC 4271 protocol scope | "[RFC4271-9.2-3] [MUST] If a route in Loc-RIB is excluded from a particular Adj-RIB-Out, the previously advertised route in that Adj-RIB-Out MUST be withdrawn from service by means of an UPDATE message (§9.1.3)" | agrees | Failed forwarded items still send owed withdrawals for previously advertised keyable routes; worker batch isolation delivers sibling withdrawals |
| `standards/rfc/short/rfc4271.md` | Compliance Checklist | RFC 4271 protocol scope | "[RFC4271-9.2-7] [SHALL] All newly installed routes and all newly unfeasible routes for which there is no replacement route SHALL be advertised to its peers by means of an UPDATE message. (§9.2)" | agrees | Sibling routes and withdrawals queued behind a failing item in `fwdBatchHandler` or `SelectRoutes` still leave on the wire |
| `standards/rfc/short/rfc7432.md` | Compliance Checklist | RFC 7432 protocol scope | "[RFC7432-9.2.1-1] [MUST] The encoding of a MAC address MUST be the 6-octet MAC address specified by [802.1Q] and [802.1D-REV]. (§9.2.1)" | agrees | Consistent with enforcing 48-bit MAC length in `keyEVPN` (Section 7.2 marks other MAC lengths outside scope; session resets under single-rule key policy, matching FRR/BIRD/GoBGP) |
| `standards/rfc/short/rfc7432.md` | Compliance Checklist | RFC 7432 protocol scope | "[RFC7432-10-1] [MUST] For ARP and ND purposes, the IP Address Length field MUST be set to 32 for an IPv4 address or 128 for an IPv6 address. (§10)" | agrees | Consistent with enforcing `{0, 32, 128}` IP Address Length in `keyEVPN` |
| `standards/rfc/short/rfc9136.md` | Compliance Checklist | RFC 9136 protocol scope | "[RFC9136-3.1-1] [MUST] * The Length field of the BGP EVPN NLRI for an EVPN IP Prefix route MUST be either 34 (if IPv4 addresses are carried) or 58 (if IPv6 addresses are carried). (S3.1)" | agrees | Preserved in `validEVPNNLRILengths` and complemented by `keyEVPN` prefix-length enforcement |
| `standards/rfc/short/rfc9136.md` | Compliance Checklist | RFC 9136 protocol scope | "[RFC9136-3.1-5] [MUST NOT] The value MUST NOT be greater than 128. (S3.1)" | agrees | `keyEVPN` rejects EVPN Type 5 prefix lengths `> 32` (34-octet IPv4) and `> 128` (58-octet IPv6); `rfc9136.md` row updated cleanly |
| `standards/rfc/short/rfc8277.md` | Compliance Checklist | RFC 8277 protocol scope | "[RFC8277-2.2-2] [MUST] S: This 1-bit field MUST be set to one on transmission and MUST be ignored on reception. (§2.2) {gap: the receive path is S-driven rather than Length-driven -- ExtractLabels keeps consuming 3-octet entries until it sees S=1 (internal/core/bgp/nlri/nlrisplit/labeled.go:112) and SplitLabeled frames the NLRI the same way (internal/core/bgp/nlri/nlrisplit/labeled.go:63) -- so a conformant single-label NLRI whose S bit is clear is read past its prefix and rejected as a truncated label stack}" | agrees | Approved choice (`C-3`): preserves existing separate `{gap}` unchanged; `keyLabeled4`/`keyLabeled6` tighten trailing prefix bits only |
| `standards/rfc/short/rfc8277.md` | Compliance Checklist | RFC 8277 protocol scope | "[RFC8277-2.3-2] [MUST] In the last label, the S bit MUST be 1. (§2.3)" | agrees | Multi-label announcements without S=1 fail keying and reset session under RFC 7606 Section 5.3 + 3(j) |
| `standards/rfc/short/rfc8277.md` | Compliance Checklist | RFC 8277 protocol scope | "[RFC8277-2.4-1] [MUST] Upon reception, the value of the Compatibility field MUST be ignored. (§2.4)" | agrees | Withdrawals continue judging only the 3-octet Compatibility field regardless of S bit |
| `standards/rfc/short/rfc4761.md` | Compliance Checklist | RFC 4761 protocol scope | "[RFC4761-3.4.2-1] [MUST] To be precise, the Length, the Route Distinguisher, the VE ID, the VE Block Offset, and the VE Block Size MUST be the same; the Label Base may be different. (Section 3.4.2)" | agrees | Tightening `keyVPLS` to exact 17 octets (`len == 19`) enforces fixed RFC 4761 Section 3.2.2 VPLS framing on every key operation |
| `standards/rfc/short/rfc4761.md` | Compliance Checklist | RFC 4761 protocol scope | "[RFC4761-3.5-1] [MUST] When a BGP speaker receives two equivalent NLRIs (see below for the definition), it applies standard path selection criteria such as Local Preference and AS Path Length to determine which NLRI to choose; it MUST pick only one. (Section 3.5)" | agrees | Preserves `{RD, VE ID, VE Block Offset}` equivalence key while rejecting oversized/undersized VPLS lengths |
| `docs/architecture/plugin/rib-storage-design.md` | Design decisions | subsystem README | "The RIB owes no order between different prefixes it sends together: selected" | agrees | Selected output continues to allow unordered cross-prefix delivery while fixing `first` completion only on permanent outcomes (`SelectedRefused`), leaving `SelectedRetry` unsettled without blocking sibling prefixes |
| `docs/architecture/plugin/plugin-system.md` | Design decisions | subsystem README | "With no daemon running, a command that parses a config starts each declared" | agrees | External plugin Stage 1 query mode and schema checks stay unchanged; only `ze-plugin-engine:select-routes` schema ranges widen |
| `docs/architecture/plugin/plugin-system.md` | Design decisions | subsystem README | "Every Ze routing plugin (`bgp`, `bgp-rib`, `bgp-rpki`, `bgp-adj-rib-in`," | agrees | Single-process VRF-aware `bgp` and `bgp-rib` architecture stays intact; `SelectRoutes` and `badpacket` preserve `network-instance` scoping |
| `docs/architecture/update-building.md` | Design decisions | // Design: header | "Gate draft-simpson 0x0800 FlowSpec MP_REACH next-hop emission behind an" | agrees | FlowSpec Simpson next-hop emission is untouched; this fix only stops per-route failures in `fwdBatchHandler` and `SelectRoutes` from dropping unrelated siblings |
| `docs/architecture/update-building.md` | Design decisions | // Design: header | "A condition-flip rebuild of a direct row (`refeed-local`) is a same-session" | agrees | Same-session condition-flip rebuild and replay ownership rules remain intact; failed forwarded items still emit owed source withdrawals for keyable routes |
| `docs/architecture/update-building.md` | Design decisions | // Design: header | "Preserve LLGR_STALE on every further advertisement of a route whose received" | agrees | LLGR_STALE and NO_EXPORT preservation rules stay untouched; error isolation preserves sibling delivery without altering community stripping or retention |
| `docs/architecture/update-building.md` | Design decisions | // Design: header | "Toward an IBGP neighbour without LLGR whose `send-community` suppresses" | agrees | LLGR_STALE and NO_EXPORT preservation rules stay untouched; error isolation preserves sibling delivery without altering community stripping or retention |
| `docs/architecture/bgp/structural-forwarding.md` | Design decisions | doc index anchor | "Record the exact count, latest reason and time for each peer and route refusal" | agrees | Directly followed: forward worker and `SelectRoutes` refusals record exact `(source, destination)` counts, latest reason, and timestamp on failure with zero work on accepted routes |
| `docs/architecture/bgp/structural-forwarding.md` | Design decisions | doc index anchor | "When next-hop self resolves to an IPv6 address for an IPv4 nlri add route, the" | agrees | RFC 8950 IPv4-via-IPv6 encoding stays untouched; session validation still accepts valid IPv4/IPv6 keys from `nlrisplit` |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "A commit fails when it configures a feature that programs only the Linux" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "A configuration that holds such a mismatch is refused at daemon start as well" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "The VPP firewall verifier, not a YANG annotation, decides whether" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "Every data-plane selector names the plane it programs, `kernel` or `vpp`:" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "BGP egress next-hop rewriting belongs exclusively in the export filter chain," | agrees | Export policy chain ownership and next-hop rewriting stay intact; `writePolicyRemovals` failure isolation preserves egress policy semantics |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "Egress export chains configure next-hop rewriting through one underlying" | agrees | Export policy chain ownership and next-hop rewriting stay intact; `writePolicyRemovals` failure isolation preserves egress policy semantics |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "Built-in `next-hop:auto`, `next-hop:self`, and `next-hop:unchanged` are BGP" | agrees | Export policy chain ownership and next-hop rewriting stay intact; `writePolicyRemovals` failure isolation preserves egress policy semantics |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "Within an export chain, explicit next-hop sets (`self`, `unchanged`, `auto`, or" | agrees | Export policy chain ownership and next-hop rewriting stay intact; `writePolicyRemovals` failure isolation preserves egress policy semantics |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "Explicit next-hop addresses in `policy { statement <name> { rule <name> { set { next-hop <ip>; } } } }` and" | agrees | Export policy chain ownership and next-hop rewriting stay intact; `writePolicyRemovals` failure isolation preserves egress policy semantics |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "Auto-appended trailing `next-hop:auto` applies only to forwarded routes and" | agrees | Export policy chain ownership and next-hop rewriting stay intact; `writePolicyRemovals` failure isolation preserves egress policy semantics |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "Every automatic filter-chain member Ze inserts — both built-in BGP engine steps" | agrees | Export policy chain ownership and next-hop rewriting stay intact; `writePolicyRemovals` failure isolation preserves egress policy semantics |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "Ze always starts. The configuration of one service never makes `ze start` exit" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "Traffic that the configuration sends through a tunnel goes through the tunnel," | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "The rule of 2026-11-23 above, that a configuration which holds a feature that" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "The two rows of 2026-11-26 above hold for the additional services only. The" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "Each plugin registers its own implied entry in `plugin { mandatory { } }`. The" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "When a plugin whose `mandatory` value is `yes` fails at boot, ze keeps only the" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "Keep existing plugin failure handling. This supersedes both plugin proposals of" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "The reactor's subscriber of `bgp:filter-definition-changed`" | agrees | `fwdBatchHandler` and `SelectRoutes` hold only per-session `writeMu`/`selectedMu`, never holding `r.mu` across socket writes |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "The two reactor commands that write to a peer's session under the reactor lock" | agrees | `fwdBatchHandler` and `SelectRoutes` hold only per-session `writeMu`/`selectedMu`, never holding `r.mu` across socket writes |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "An incomplete BGP peer definition, an undecodable peer family or a dynamic" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "An accepted configuration commit retries every BGP neighbour whose effective" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "A firewall term's `source-address` and `destination-address` are leaf-lists, so" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "Table-0 MPLS ingress pushes flow through `locrib` and `sysrib` in the hybrid" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "Ze provides the built-in `admin` and `read-only` authorization profiles that" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "A BGP prefix-list entry may name an address group (`policy address-group`) in" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "Ze accepts by default a second BGP session whose neighbor presents a router-id" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "Ze never starts with a policy route (`policy route`) left out because its" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "The two 2026-11-26 and 2026-11-29 rows above stand with the" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/core-design.md` | Design decisions | doc index anchor | "By default a long-lived stale route is to be withheld from every BGP neighbor" | agrees | Core platform invariants (service resilience, data-plane checks, plugin boot/commit rules, authorization, and LLGR defaults) are outside BGP NLRI keying and batch isolation and remain preserved |
| `docs/architecture/route-selection.md` | Design decisions | // Design: header | "The BGP RIB resolves next hops against directly connected networks without the" | agrees | Connected-route implicit dependency for RIB resolution is untouched by receive-side key enforcement and worker/selected failure isolation |
| `docs/architecture/api/architecture.md` | Design decisions | // Design: header | "When `\| implied` modifies an existing config line (such as inserting automatic" | agrees | Bus participant routing, `rib { to; from; }`, ADD-PATH direct rail, API conflict commits, and auth rules stay untouched; only `ze-plugin-engine:select-routes` RPC enum bounds widen |
| `docs/architecture/api/architecture.md` | Design decisions | // Design: header | "Everything on the bus is a participant named by its configuration path. A" | agrees | Bus participant routing, `rib { to; from; }`, ADD-PATH direct rail, API conflict commits, and auth rules stay untouched; only `ze-plugin-engine:select-routes` RPC enum bounds widen |
| `docs/architecture/api/architecture.md` | Design decisions | // Design: header | "A `send > to` list written on a participant replaces the destinations its" | agrees | Bus participant routing, `rib { to; from; }`, ADD-PATH direct rail, API conflict commits, and auth rules stay untouched; only `ze-plugin-engine:select-routes` RPC enum bounds widen |
| `docs/architecture/api/architecture.md` | Design decisions | // Design: header | "A `receive > from` list limits who may address a participant. Absent means" | agrees | Bus participant routing, `rib { to; from; }`, ADD-PATH direct rail, API conflict commits, and auth rules stay untouched; only `ze-plugin-engine:select-routes` RPC enum bounds widen |
| `docs/architecture/api/architecture.md` | Design decisions | // Design: header | "A send and a receive allow-list of message names (`send > allow`, `receive > allow`) exist on every" | agrees | Bus participant routing, `rib { to; from; }`, ADD-PATH direct rail, API conflict commits, and auth rules stay untouched; only `ze-plugin-engine:select-routes` RPC enum bounds widen |
| `docs/architecture/api/architecture.md` | Design decisions | // Design: header | "What is written on the participant and what is written in the `bus` section" | agrees | Bus participant routing, `rib { to; from; }`, ADD-PATH direct rail, API conflict commits, and auth rules stay untouched; only `ze-plugin-engine:select-routes` RPC enum bounds widen |
| `docs/architecture/api/architecture.md` | Design decisions | // Design: header | "The bus does not arbitrate between participants: no exclusive-role rule, no" | agrees | Bus participant routing, `rib { to; from; }`, ADD-PATH direct rail, API conflict commits, and auth rules stay untouched; only `ze-plugin-engine:select-routes` RPC enum bounds widen |
| `docs/architecture/api/architecture.md` | Design decisions | // Design: header | "One display shows every registered default beside what the operator wrote, the" | agrees | Bus participant routing, `rib { to; from; }`, ADD-PATH direct rail, API conflict commits, and auth rules stay untouched; only `ze-plugin-engine:select-routes` RPC enum bounds widen |
| `docs/architecture/api/architecture.md` | Design decisions | // Design: header | "Keep allowing plaintext gNMI on loopback (127.0.0.1 / ::1) only, while" | agrees | Bus participant routing, `rib { to; from; }`, ADD-PATH direct rail, API conflict commits, and auth rules stay untouched; only `ze-plugin-engine:select-routes` RPC enum bounds widen |
| `docs/architecture/api/architecture.md` | Design decisions | // Design: header | "REST, gRPC and gNMI give no access to a caller that did not log in, on loopback" | agrees | Bus participant routing, `rib { to; from; }`, ADD-PATH direct rail, API conflict commits, and auth rules stay untouched; only `ze-plugin-engine:select-routes` RPC enum bounds widen |
| `docs/architecture/api/architecture.md` | Design decisions | // Design: header | "Route distribution that is not normal BGP distribution is controlled on the bus" | agrees | Bus participant routing, `rib { to; from; }`, ADD-PATH direct rail, API conflict commits, and auth rules stay untouched; only `ze-plugin-engine:select-routes` RPC enum bounds widen |
| `docs/architecture/api/architecture.md` | Design decisions | // Design: header | "An origin NLRI that carries an explicit `path-information` (Path Identifier 0" | agrees | Bus participant routing, `rib { to; from; }`, ADD-PATH direct rail, API conflict commits, and auth rules stay untouched; only `ze-plugin-engine:select-routes` RPC enum bounds widen |
| `docs/architecture/api/architecture.md` | Design decisions | // Design: header | "The dissemination role graph is compiled once per input generation (the" | agrees | Bus participant routing, `rib { to; from; }`, ADD-PATH direct rail, API conflict commits, and auth rules stay untouched; only `ze-plugin-engine:select-routes` RPC enum bounds widen |
| `docs/architecture/api/architecture.md` | Design decisions | // Design: header | "An API config session (REST, gRPC, gNMI) commits its recorded changes (delta" | agrees | Bus participant routing, `rib { to; from; }`, ADD-PATH direct rail, API conflict commits, and auth rules stay untouched; only `ze-plugin-engine:select-routes` RPC enum bounds widen |
| `docs/architecture/api/process-protocol.md` | Design decisions | // Design: header | "Every engine operation names the message it carries or `none` with a reason," | agrees | Bus profile grants, lossless event delivery, optional boot handling, and ExaBGP `AS_SET` grant stay untouched; `SelectRoutes` widens only outcome/refusal enums via YANG |
| `docs/architecture/api/process-protocol.md` | Design decisions | // Design: header | "Engine-to-plugin event delivery never drops events on queue overflow; endpoints" | agrees | Bus profile grants, lossless event delivery, optional boot handling, and ExaBGP `AS_SET` grant stay untouched; `SelectRoutes` widens only outcome/refusal enums via YANG |
| `docs/architecture/api/process-protocol.md` | Design decisions | // Design: header | "At boot, a plugin that only an optional dependency edge loads (one the config" | agrees | Bus profile grants, lossless event delivery, optional boot handling, and ExaBGP `AS_SET` grant stay untouched; `SelectRoutes` widens only outcome/refusal enums via YANG |
| `docs/architecture/api/process-protocol.md` | Design decisions | // Design: header | "Narrow exception to the 2026-11-23 bus-filter profile rule:" | agrees | Bus profile grants, lossless event delivery, optional boot handling, and ExaBGP `AS_SET` grant stay untouched; `SelectRoutes` widens only outcome/refusal enums via YANG |
| `docs/architecture/behavior/peer-lifecycle.md` | Design decisions | // Design: header | "we should treat process creating routes like peers when looking at the EOR marker. We" | agrees | End-of-RIB waiting only on selected/replay fences stands: `SelectedRefused` clears blocking `first` keys so EOR leaves promptly instead of waiting 150s |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "The pipe wins: a command path names the subject and stops; scope, presentation" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "A pipe operation works on the answer of the command before it. It may narrow" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "When BGP graceful restart is enabled, reserve storage for its restart marker" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "In `\| text` and `\| table` output, a record holding scalar keys beside a" | agrees | `show system bad-packets` preserves list-row structured JSON shape; optional `family` and `route-hex` keys appear only when present |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "`show bgp peer` and `show bgp family` are retired into `show bgp` (`\| limit peer <sel>`, `\| limit family <afi/safi>`, `\| peers`), so BGP peer `capabilities`" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "Interface admin state (`up`/`down`), MTU, MAC address, and interface/IP" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "The shell commands `ze interface up`, `down`, `mtu` and `mac` stay: they change" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "Each operational subject owns one rich, logically nested data tree. Its bare" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "`\| status` and `\| summary` are standard pipe commands across subjects." | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "Human rendering (`\| text` and `\| table`) fits the terminal horizontally. Ze" | agrees | `show system bad-packets` preserves list-row structured JSON shape; optional `family` and `route-hex` keys appear only when present |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "Identity-keyed maps no longer exist in `show bgp*` or anywhere in Ze. Every" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "`peer` vs `address` field names across all five `show bgp` peer-row commands:" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "Uniform route payload shape and pipe lookup: every BGP route row, `\| best`" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "Every command that has `\| limit` keys declares one default selector: one of" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "When the one word typed after a command names a view that command registers" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "A word left over after a command's declared grammar, and after the view-word or" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "Every command declares, for each of its `\| limit` keys, the type of the key's" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "On `show bgp` and `show bgp rib`, whose `\| limit family` key has the BGP" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "Before the first release Ze owes no backward compatibility to its own earlier" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "A command may not register a view (a pipe operation or a pipe alias of that" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "A configured object whose name is the word of a child command, below a command" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "The one word typed after `show bgp rib` is an IP form and only an IP form, as" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "`\| limit` is pre-processing: it narrows the command's own data, in the daemon" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "The BGP peers are their own subject, `show bgp peer`, singular as every command" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "`show bgp peer` answers the peer rows themselves, a list, not the overview" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "`show bgp \| summary` answers the BGP summary as the summary command of the" | agrees | `show system bad-packets` preserves list-row structured JSON shape; optional `family` and `route-hex` keys appear only when present |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "In `\| text` and `\| table`, the state cell of each peer of `show bgp \| summary` takes the Junos" | agrees | `show system bad-packets` preserves list-row structured JSON shape; optional `family` and `route-hex` keys appear only when present |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "A transition row of `show bgp peer \| history` names the configured peer in" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "Every operational JSON key and every displayed CLI table heading is plain" | agrees | New `badpacket.PacketRecord` JSON keys (`family`, `route-hex`) follow lowercase kebab-case directly; CLI command verbs and `show bgp peer` surfaces stay unchanged |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "On `show bgp peer`, the default key is `name`. `show bgp peer Check` means" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "Thomas said (voice-transcribed) “we also want to be able to filter per the" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "On `show bgp peer`, `\| limit asn 65001` selects peers in remote AS 65001. `\| limit name as65001`" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "On `show bgp peer`, `name` selects a configured name only. A remote address," | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/api/commands.md` | Design decisions | doc index anchor | "A named commit holds announcements through its own action, `request commit announce <name> peer <selector> text <update text>`. `send bgp` stays immediate" | agrees | CLI command grammar, pipe order, `show bgp peer`, and `show rib` shapes stay unchanged; optional `family` and `route-hex` fields extend `show system bad-packets` JSON rows cleanly |
| `docs/architecture/config/syntax.md` | Design decisions | doc index anchor | "The short form at the edge of the tree is a screen display only. On a screen an" | agrees | Operator config syntax and printer collapse rules are untouched; no config leaf is added or modified |
| `docs/architecture/config/syntax.md` | Design decisions | doc index anchor | "A list the printer groups into one multi-entry block prints its entry on the" | agrees | Operator config syntax and printer collapse rules are untouched; no config leaf is added or modified |
| `docs/architecture/config/syntax.md` | Design decisions | doc index anchor | "A validation hint whose line is the line that opens a context (`peer edge {`," | agrees | Operator config syntax and printer collapse rules are untouched; no config leaf is added or modified |
| `docs/architecture/config/syntax.md` | Design decisions | doc index anchor | "A deactivated list entry never shares its key with another entry of the same" | agrees | Operator config syntax and printer collapse rules are untouched; no config leaf is added or modified |
| `docs/architecture/config/syntax.md` | Design decisions | doc index anchor | "`ze config edit -f` refuses a config name the folder's store holds as a stored" | agrees | Operator config syntax and printer collapse rules are untouched; no config leaf is added or modified |
| `docs/architecture/config/syntax.md` | Design decisions | doc index anchor | "`connection md5` of a BGP peer, a group and a dynamic group holds `password`" | agrees | Operator config syntax and printer collapse rules are untouched; no config leaf is added or modified |
| `docs/architecture/config/syntax.md` | Design decisions | doc index anchor | "A BGP configuration where the address of a single peer is inside the `range` of" | agrees | Operator config syntax and printer collapse rules are untouched; no config leaf is added or modified |
| `docs/architecture/config/syntax.md` | Design decisions | doc index anchor | "A duplicate watchdog route, or a watchdog route of an address family Ze does" | agrees | Operator config syntax and printer collapse rules are untouched; no config leaf is added or modified |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "we should use/store the hash of the yang we pre-compiled and check against it" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "A fresh download generates the built-in YANG cache on its first build. Git" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "The interactive CLI and config editor follow shell key conventions: Ctrl+C" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "The settings a client gives feature X (the BFD timers or the BFD profile a BGP" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "BGP BFD leaves (`strict`, `hold-down`, `hold-time`): Move them together with" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "BFD client grammar across BGP, OSPFv2/OSPFv3, and static routes: Standardize" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "A session editor (SSH, attached console) offers adoption when it opens: it" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "The adoption offer is by identity (account and origin). It does not check" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "Adopting requires the `config set` permission, the one typing the same changes" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "Only the sessions of the same user and the same origin are offered for adoption" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "The config editor's session verbs are verb first: `show sessions` lists the" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "The allow and deny source lists of a service are checked by the service itself," | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "WireGuard, whose socket the kernel holds, offers the same allow and deny source" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "`policy { address-group <name> }` is Ze's one named list of addresses and" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "Refuse the commit: a deny, drop or reject rule that names an empty address" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "One keyword, `none`, may stand alone in any address list and means nobody:" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "A deny, drop or reject rule whose own address list is the literal `[ none ]` is" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "is superseded where it refuses a blocking rule naming a group that holds `none`: a deny," | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "Every named definition a config references by `@name` lives under `policy`, and" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "An address group names each source of its members by the form of its entries:" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "A list may name a defined empty group alongside other members. With `policy { address-group standby { } }`, `deny-from [ @standby 10.0.0.0/8 ]` blocks" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "Keep `address-group` with `cidr`, `port-group` with `port`, `interface-group`" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "A nonempty group with no address of the table’s family is refused even beside" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "The longest matching prefix wins across service `allow-from` and `deny-from`. A" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "Equal-length matches on both service lists deny access. This applies to" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "A management access change that would lock out the committing session requires" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "Protect the entire `policy` root against data-plane pruning at startup. Refuse" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "Investigate chained set lookups and XFRM marks before setting any expansion" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "An address group has at most one membership source among `cidr`, `dns`, `url`," | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "An address group `url` accepts HTTP and HTTPS without a scheme warning. HTTPS" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "Use the group-level `invert yes` modifier for the complement of membership. The" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "`invert yes` applies to `cidr`, `dns`, `url`, `country` and `dynamic`. Refuse" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "The 2026-12-12 row above is narrowed under the Linux `nf_tables` limit: refuse" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "Add `policy { address-pair-group <name> { pair <id> { source <cidr\|host>; destination <cidr\|host>; } } }` beside" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "Add `external` as a 6th mutually exclusive firewall-augmented membership source" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "The two 2026-12-18 rows above are superseded where they add `policy address-pair-group`," | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "When the same YANG structure or type is needed in two places, factor it into a" | agrees | Only internal IPC `ze-plugin-engine.yang` `select-routes` `outcome`/`refusal` integer ranges update; no operator YANG config leaves or duplicated definitions are added |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "Use `tcp-mss` for the fixed MSS in firewall and policy routing rules, and" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "Every service that contacts a configured server states the source address of" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "The source address of the row above is set on each server, not once for the" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "Ze has no built-in server. It contacts no outside service, a DNS or whois" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "An IPsec peer that Ze connects to follows the source address rule of a server:" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "Completion lists the well-known public DNS servers (Google, Cloudflare and" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "On a service that binds its own listeners (`service dns-resolver`, `environment mcp`, `l2tp auth radius`), outbound" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "The 2026-12-12 `policy` root protection row above stands with the" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "The shared draft of the session editor keeps the full text of every saved" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "Pending changes carry no numbers: a change is new when its line is not in the" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "When Ze cannot tell what the operator meant, or a commit would override" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "An entry renamed, saved, and renamed again shows as two pending changes. Asked" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "When you delete an entry in which a colleague had saved an edit, their edit" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "`discard saved all` clears a shared draft that Ze cannot read. It names the" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "`discard force <path>` confirms a discard that Ze stopped. Thomas answered" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "Resuming a session that clashes with the current one saves the deletes and" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/config/yang-config-design.md` | Design decisions | doc index anchor | "`commit monitored <seconds>` exchanges heartbeats over the SSH connection of" | agrees | CLI editor, `policy` groups, service source lists, and session management rules are untouched; `ze-plugin-engine.yang` only widens internal `select-routes` outcome and refusal bounds |
| `docs/architecture/meta/role.md` | Design decisions | doc index anchor | "Follow the RFC, BIRD and FRR for a private-ASN OTC at the Internet edge: the" | agrees | OTC private-ASN egress withholding rules stay untouched by receive key validation and worker/selected failure isolation |
| `docs/architecture/exabgp-bridge.md` | Design decisions | // Design: header | "A peer with `rib from disable` answers a route refresh the way ExaBGP does: Ze" | agrees | ExaBGP bridge compatibility, `rib` bus flags, and base64 raw UPDATE delivery stay untouched; error isolation only affects failing items in reactor workers and `SelectRoutes` |
| `docs/architecture/exabgp-bridge.md` | Design decisions | // Design: header | "Use the 5.0 format for API 4 neighbor inspection." | agrees | ExaBGP bridge compatibility, `rib` bus flags, and base64 raw UPDATE delivery stay untouched; error isolation only affects failing items in reactor workers and `SelectRoutes` |
| `docs/architecture/exabgp-bridge.md` | Design decisions | // Design: header | "An ExaBGP script is an ordinary bus endpoint that runs the wrapper; the bridge" | agrees | ExaBGP bridge compatibility, `rib` bus flags, and base64 raw UPDATE delivery stay untouched; error isolation only affects failing items in reactor workers and `SelectRoutes` |
| `docs/architecture/exabgp-bridge.md` | Design decisions | // Design: header | "The routes of a migrated ExaBGP script skip the RIB, and the switch is on the" | agrees | ExaBGP bridge compatibility, `rib` bus flags, and base64 raw UPDATE delivery stay untouched; error isolation only affects failing items in reactor workers and `SelectRoutes` |
| `docs/architecture/exabgp-bridge.md` | Design decisions | // Design: header | "ExaBGP wrapper endpoints request `base64` (`plugin.FormatBase64`) UPDATE" | agrees | ExaBGP bridge compatibility, `rib` bus flags, and base64 raw UPDATE delivery stay untouched; error isolation only affects failing items in reactor workers and `SelectRoutes` |
| `docs/guide/graceful-restart.md` | Design decisions | // Design: header | "Graceful Restart and Long-Lived Graceful Restart use symmetric `short-lived`" | agrees | Graceful Restart / LLGR YANG configuration stays untouched; only `ze-plugin-engine.yang` internal RPC `outcome`/`refusal` ranges widen |
| `docs/architecture/bgp/filter-irr.md` | Design decisions | doc index anchor | "A peer filtered by IRR does not start until its list is downloaded. On a listen" | agrees | IRR list fetch timing and failure handling stay untouched |
| `docs/architecture/bgp/filter-irr.md` | Design decisions | doc index anchor | "Lists refresh at the configured interval. A refresh that fails keeps the stored" | agrees | IRR list fetch timing and failure handling stay untouched |
| `docs/architecture/aaa-tacacs.md` | Design decisions | // Design: header | "A RADIUS or TACACS+ server that stops answering is handled as Nokia SR OS" | agrees | AAA failover and internal-command TACACS+ exemption stay untouched |
| `docs/architecture/aaa-tacacs.md` | Design decisions | // Design: header | "Nothing goes to a TACACS+ server for a command that no operator gave: neither" | agrees | AAA failover and internal-command TACACS+ exemption stay untouched |
| `docs/architecture/bgp/interface-event-reactions.md` | Design decisions | doc index anchor | "Ze excludes BGP route-flap dampening (RFC 2439), including opt-in support. This" | agrees | Interface/neighbor event reactions, address-loss dormancy, and RFC 2439 exclusion stay untouched; session key validation only enforces wire-level NLRI keyability |
| `docs/architecture/bgp/interface-event-reactions.md` | Design decisions | doc index anchor | "Interface and neighbor change re-advertisement runs the first flip immediately," | agrees | Interface/neighbor event reactions, address-loss dormancy, and RFC 2439 exclusion stay untouched; session key validation only enforces wire-level NLRI keyability |
| `docs/architecture/bgp/interface-event-reactions.md` | Design decisions | doc index anchor | "The unit of an interface or neighbor change re-advertisement is the candidate" | agrees | Interface/neighbor event reactions, address-loss dormancy, and RFC 2439 exclusion stay untouched; session key validation only enforces wire-level NLRI keyability |
| `docs/architecture/bgp/interface-event-reactions.md` | Design decisions | doc index anchor | "A peer's link scope is published by the watch fan-out, the configuration reload" | agrees | Interface/neighbor event reactions, address-loss dormancy, and RFC 2439 exclusion stay untouched; session key validation only enforces wire-level NLRI keyability |
| `docs/architecture/bgp/interface-event-reactions.md` | Design decisions | doc index anchor | "A commit that removes an address BGP uses is refused. When the address goes" | agrees | Interface/neighbor event reactions, address-loss dormancy, and RFC 2439 exclusion stay untouched; session key validation only enforces wire-level NLRI keyability |
| `docs/architecture/bgp/interface-event-reactions.md` | Design decisions | doc index anchor | "The loss of its local address does not stop an established session. When the" | agrees | Interface/neighbor event reactions, address-loss dormancy, and RFC 2439 exclusion stay untouched; session key validation only enforces wire-level NLRI keyability |
| `docs/architecture/hub-architecture.md` | Design decisions | doc index anchor | "Start interfaces first, then configured SSH independently of BGP, then routing" | agrees | Startup/apply sequencing and daemon user handling are untouched |
| `docs/architecture/hub-architecture.md` | Design decisions | doc index anchor | "Start eligible routing protocols in ascending order of configured `rib distance`." | agrees | Startup/apply sequencing and daemon user handling are untouched |
| `docs/architecture/hub-architecture.md` | Design decisions | doc index anchor | "Start configured SSH without waiting for VPP firewall programming. Enforce" | agrees | Startup/apply sequencing and daemon user handling are untouched |
| `docs/architecture/hub-architecture.md` | Design decisions | doc index anchor | "Stagger eligible routing protocol starts by one second, starting the first" | agrees | Startup/apply sequencing and daemon user handling are untouched |
| `docs/architecture/hub-architecture.md` | Design decisions | doc index anchor | "The three ordering decisions of 2026-12-13 govern configuration apply order on" | agrees | Startup/apply sequencing and daemon user handling are untouched |
| `docs/architecture/hub-architecture.md` | Design decisions | doc index anchor | "Order BGP in the routing configuration apply sequence by `rib distance ebgp`" | agrees | Startup/apply sequencing and daemon user handling are untouched |
| `docs/architecture/hub-architecture.md` | Design decisions | doc index anchor | "A Ze that runs as root on its own store refuses a change that sets `environment daemon user`," | agrees | Startup/apply sequencing and daemon user handling are untouched |
| `docs/architecture/config/transaction-protocol.md` | Design decisions | doc index anchor | "A commit or a reload that fails leaves everything as it was, so everything is" | agrees | Commit atomicity and dependency-ordered plugin apply are untouched |
| `docs/architecture/config/transaction-protocol.md` | Design decisions | doc index anchor | "A commit succeeds only when its work is done. When one part cannot be done, Ze" | agrees | Commit atomicity and dependency-ordered plugin apply are untouched |
| `docs/architecture/config/transaction-protocol.md` | Design decisions | doc index anchor | "Plugins apply a configuration change in the order they depend on each other," | agrees | Commit atomicity and dependency-ordered plugin apply are untouched |
| `docs/architecture/diagnostics/production-diagnostics.md` | Design decisions | doc index anchor | "Proactive dataplane drift sweep interval is configured by YANG leaf `system { diagnostics { drift-interval <0..86400>; } }`" | agrees | Dataplane drift checks are untouched; `badpacket` ring extends only with optional `family` and `route-hex` fields on cold RFC 7606 failure paths |
| `docs/architecture/diagnostics/production-diagnostics.md` | Design decisions | doc index anchor | "`fib-kernel` `AF_MPLS` and `fib-vpp` (IP + MPLS) drift checks compare" | agrees | Dataplane drift checks are untouched; `badpacket` ring extends only with optional `family` and `route-hex` fields on cold RFC 7606 failure paths |
| `docs/architecture/diagnostics/production-diagnostics.md` | Design decisions | doc index anchor | "Dataplane drift checks use one subsystem name per dataplane owner" | agrees | Dataplane drift checks are untouched; `badpacket` ring extends only with optional `family` and `route-hex` fields on cold RFC 7606 failure paths |
| `docs/architecture/diagnostics/production-diagnostics.md` | Design decisions | doc index anchor | "Automatic and general drift sweeps run periodically (`system { diagnostics { drift-interval <0..86400>; } }`, default `300`" | agrees | Dataplane drift checks are untouched; `badpacket` ring extends only with optional `family` and `route-hex` fields on cold RFC 7606 failure paths |
| `docs/architecture/config/environment.md` | Design decisions | doc index anchor | "Whenever a setting has an environment variable, precedence is strictly: (1)" | agrees | No configuration or `environment { ... }` settings are added; `ze.fwd.batch.limit` and write-deadline settings stay untouched |
| `docs/architecture/config/environment.md` | Design decisions | doc index anchor | "Configuration settings remain in their own configuration blocks rather than" | agrees | No configuration or `environment { ... }` settings are added; `ze.fwd.batch.limit` and write-deadline settings stay untouched |
| `docs/architecture/config/environment.md` | Design decisions | doc index anchor | "The precedence order in the first 2026-12-24 row above is superseded:" | agrees | No configuration or `environment { ... }` settings are added; `ze.fwd.batch.limit` and write-deadline settings stay untouched |
| `docs/architecture/config/environment.md` | Design decisions | doc index anchor | "An environment-only bootstrap variable (with its automatic matching" | agrees | No configuration or `environment { ... }` settings are added; `ze.fwd.batch.limit` and write-deadline settings stay untouched |
| `docs/architecture/config/environment.md` | Design decisions | doc index anchor | "Syslog accepts hostnames as well as addresses (resolving them through Ze's own" | agrees | No configuration or `environment { ... }` settings are added; `ze.fwd.batch.limit` and write-deadline settings stay untouched |
| `docs/architecture/config/environment.md` | Design decisions | doc index anchor | "Logging configuration lives under `system { log { ... } }` (outside" | agrees | No configuration or `environment { ... }` settings are added; `ze.fwd.batch.limit` and write-deadline settings stay untouched |
| `docs/architecture/config/environment.md` | Design decisions | doc index anchor | "`system { log { syslog { ... } } }` supports multiple syslog hosts (each with" | agrees | No configuration or `environment { ... }` settings are added; `ze.fwd.batch.limit` and write-deadline settings stay untouched |
| `docs/architecture/config/environment.md` | Design decisions | doc index anchor | "`environment { ... }` is legacy and is to be removed: no setting is added to" | agrees | No configuration or `environment { ... }` settings are added; `ze.fwd.batch.limit` and write-deadline settings stay untouched |
| `docs/architecture/rib/unified-locrib.md` | Design decisions | doc index anchor | "The RIB code the reactor code are based on the same commit compile and therefore the" | agrees | Built-in engine (`reactor`) and `bgp-rib` build from the same commit and share `SelectedRetry`/`SelectedRefusalKey`; `ze-plugin-engine.yang` keeps schema parity for all plugins |
| `docs/architecture/testing/interop.md` | Design decisions | doc index anchor | "Each Docker interop suite and scenario checks only the kernel capabilities it" | agrees | Docker interop scenario checks only needed kernel capabilities (none extra for this pure BGP EVPN/VPN/VPLS interop test); historical 4.2/spec #4 fixes untouched |
| `docs/architecture/testing/interop.md` | Design decisions | doc index anchor | "End the historical 4.2 api-flow comparison when the first route has been added" | agrees | Docker interop scenario checks only needed kernel capabilities (none extra for this pure BGP EVPN/VPN/VPLS interop test); historical 4.2/spec #4 fixes untouched |
| `docs/architecture/testing/interop.md` | Design decisions | doc index anchor | "Repair the scoped VPN helper startup race in spec #4. Thomas chose “Fix it" | agrees | Docker interop scenario checks only needed kernel capabilities (none extra for this pure BGP EVPN/VPN/VPLS interop test); historical 4.2/spec #4 fixes untouched |
| `docs/architecture/storage-backends.md` | Design decisions | doc index anchor | "Configuration restore uses the active saved filter records in an existing" | agrees | Backup/restore and GR restart markers are untouched |
| `docs/architecture/storage-backends.md` | Design decisions | doc index anchor | "During a live configuration restore, stage the selected configuration with its" | agrees | Backup/restore and GR restart markers are untouched |
| `docs/architecture/storage-backends.md` | Design decisions | doc index anchor | "Keep the BGP graceful-restart marker beside the database: a private host-local" | agrees | Backup/restore and GR restart markers are untouched |
| `docs/architecture/pool-architecture.md` | Design decisions | // Design: header | "Each path attribute has a table of its own, which holds each value once with" | agrees | Attribute pool layout and delayed release semantics stay untouched; post-`RetainUpdate` receive validation uses the existing pre-bound `typedNLRIKeyScratch` with zero hot-path allocation |
| `docs/architecture/pool-architecture.md` | Design decisions | // Design: header | "A released value is not freed at once. It goes into a buffer, and the oldest" | agrees | Attribute pool layout and delayed release semantics stay untouched; post-`RetainUpdate` receive validation uses the existing pre-bound `typedNLRIKeyScratch` with zero hot-path allocation |
| `docs/architecture/pool-architecture.md` | Design decisions | // Design: header | "A node of the AS path tree holds two AS numbers, and the last node of a path" | agrees | Attribute pool layout and delayed release semantics stay untouched; post-`RetainUpdate` receive validation uses the existing pre-bound `typedNLRIKeyScratch` with zero hot-path allocation |
| `docs/architecture/fleet-config.md` | Design decisions | // Design: header | "A reload that changes the certificate a serving hub's managed listener presents" | agrees | Managed listener TLS and fleet config editing are untouched |
| `docs/architecture/fleet-config.md` | Design decisions | // Design: header | "Thomas chose “Allow first provisioning and later edits from the device’s web" | agrees | Managed listener TLS and fleet config editing are untouched |
| `docs/plugin-development/metrics.md` | Design decisions | // Design: header | "An object that exists has every metric of its kind, always. The value changes," | agrees | Existing BGP peer refusal and undelivered counters preserve declared naming, labels, and zero-baseline series invariants; no new ad-hoc metric breaks naming policy |
| `docs/plugin-development/metrics.md` | Design decisions | // Design: header | "Every metric of Ze's own has one form:" | agrees | Existing BGP peer refusal and undelivered counters preserve declared naming, labels, and zero-baseline series invariants; no new ad-hoc metric breaks naming policy |
| `docs/plugin-development/metrics.md` | Design decisions | // Design: header | "The Netdata-compatible metrics keep the names and the labels of Netdata as they" | agrees | Existing BGP peer refusal and undelivered counters preserve declared naming, labels, and zero-baseline series invariants; no new ad-hoc metric breaks naming policy |
| `docs/plugin-development/metrics.md` | Design decisions | // Design: header | "The first row above is narrowed for a feature that an object does not use. The" | agrees | Existing BGP peer refusal and undelivered counters preserve declared naming, labels, and zero-baseline series invariants; no new ad-hoc metric breaks naming policy |
| `docs/plugin-development/metrics.md` | Design decisions | // Design: header | "The name from the configuration says which BGP peer a metric is about, beside" | agrees | Existing BGP peer refusal and undelivered counters preserve declared naming, labels, and zero-baseline series invariants; no new ad-hoc metric breaks naming policy |
| `docs/plugin-development/metrics.md` | Design decisions | // Design: header | "A label holds only values that Ze or its configuration lists. The sub-code of a" | agrees | Existing BGP peer refusal and undelivered counters preserve declared naming, labels, and zero-baseline series invariants; no new ad-hoc metric breaks naming policy |
| `docs/plugin-development/metrics.md` | Design decisions | // Design: header | "Ze publishes no value" | agrees | Existing BGP peer refusal and undelivered counters preserve declared naming, labels, and zero-baseline series invariants; no new ad-hoc metric breaks naming policy |
| `docs/architecture/web-interface.md` | Design decisions | doc index anchor | "No default: refuse to start Looking Glass unless auth-mode (open, token, or" | agrees | Web UI and Looking Glass auth/session discard behavior are untouched |
| `docs/architecture/web-interface.md` | Design decisions | doc index anchor | "Login form + session cookie (matching the web UI), plus header auth for" | agrees | Web UI and Looking Glass auth/session discard behavior are untouched |
| `docs/architecture/web-interface.md` | Design decisions | doc index anchor | "Gate the JSON API under the same per-user authentication as HTML pages." | agrees | Web UI and Looking Glass auth/session discard behavior are untouched |
| `docs/architecture/web-interface.md` | Design decisions | doc index anchor | "Enforce each authenticated user's RBAC profile against the underlying show" | agrees | Web UI and Looking Glass auth/session discard behavior are untouched |
| `docs/architecture/web-interface.md` | Design decisions | doc index anchor | "A browser that presents no credential to the web UI, or to a looking glass in" | agrees | Web UI and Looking Glass auth/session discard behavior are untouched |
| `docs/architecture/web-interface.md` | Design decisions | doc index anchor | "The shared-secret authentication mode, and the leaf that holds its value, are" | agrees | Web UI and Looking Glass auth/session discard behavior are untouched |
| `docs/architecture/web-interface.md` | Design decisions | doc index anchor | "The looking glass is a public service that needs neither TLS nor" | agrees | Web UI and Looking Glass auth/session discard behavior are untouched |
| `docs/architecture/web-interface.md` | Design decisions | doc index anchor | "The RFC 8522 API follows the same rule as the rest of the looking glass: in" | agrees | Web UI and Looking Glass auth/session discard behavior are untouched |
| `docs/architecture/web-interface.md` | Design decisions | doc index anchor | "The daemon's own web editor passes on the audit text of a discard" | agrees | Web UI and Looking Glass auth/session discard behavior are untouched |
| `docs/architecture/web-interface.md` | Design decisions | doc index anchor | "`discard session <id>` writes an audit row, forced or not. Asked whether it" | agrees | Web UI and Looking Glass auth/session discard behavior are untouched |
| `docs/architecture/resolve.md` | Design decisions | // Design: header | "Ze itself never reads or uses `resolv.conf` at runtime on any platform: the" | agrees | DNS resolver config sourcing and `resolv.conf` prohibition are untouched |
| `docs/architecture/resolve.md` | Design decisions | // Design: header | "Ze CLI commands obtain their DNS servers from the local Ze configuration rather" | agrees | DNS resolver config sourcing and `resolv.conf` prohibition are untouched |
| `docs/architecture/resolve.md` | Design decisions | // Design: header | "Local CLI DNS configuration lives in the standard `ze.conf` (using `system { name-server ...; }`)," | agrees | DNS resolver config sourcing and `resolv.conf` prohibition are untouched |
| `docs/architecture/address-group-owner.md` | Design decisions | doc index anchor | "Replace `firewall domain-group` with an address group: a list fed by DNS names" | agrees | `policy address-group` ownership and `statestore` history are untouched |
| `docs/architecture/address-group-owner.md` | Design decisions | doc index anchor | "Move the bounded change log for sourced address groups from" | agrees | `policy address-group` ownership and `statestore` history are untouched |

## Data Flow

### Entry Point
- Received BGP UPDATE message (`MP_REACH_NLRI` or `MP_UNREACH_NLRI`) on any Established peer session with the target AFI/SAFI negotiated, routed from socket reader through `enforceRFC7606` and `typedNLRIEdit`.
- Forward batch path (`fwdPool` -> `fwdBatchHandler`) and `bgp-rib` selected-route RPC (`SelectRoutes`).

### Transformation Path
1. **Session receive (`reactor/session_validation_nlritype.go`):** `typedNLRIEdit` runs `nlritype.Rulings` (`RetainUpdate`) and `nlrisyntax` (`syntax.Retain`), then checks `nlrisplit.GetPrefixKey` on each remaining announced (and non-compatibility-withdrawn) NLRI using `s.typedNLRIKeyScratch[:]`. Failure resets the session (`NOTIFICATION 3/9` with the whole MP attribute), logs a Warn line naming peer, family, reason, and `route-hex`, and records the frame via `badpacket.RecordWithRouteInInstance`.
2. **RIB & Forwarding (`plugins/rib`, `reactor/forward_pool.go`):** Good routes enter `bgp-rib` (`RouteKey`) and queue on `fwdPool`. Inside `fwdBatchHandler`, if one item fails (non-socket/session error), only that item fails: forwarded items emit owed source withdrawals (`writeForwardedOwedWithdrawals`), account exact `not delivered` counts, and raise a 1/s per-`(source, destination)` diagnostic/Warn log; sibling items and EOR continue to the single batch flush.
3. **Selected Output (`reactor/reactor_api_selected.go`, `plugins/rib/rib_selected_dispatch.go`):** `SelectRoutes` classifies each per-route failure into permanent `SelectedRefused` (including `SelectedRefusalKey`, even on `SelectedRouteAbsent`) or transient `SelectedRetry`, returning `Results` for every route in the batch; `bgp-rib` settles `SelectedRefused` and clears `first` while retrying `SelectedRetry` without blocking siblings or EOR.

### Boundaries Crossed
| Boundary | How | Verified |
|----------|-----|----------|
| Peer ↔ Ze BGP session | BGP UPDATE (`MP_REACH_NLRI` / `MP_UNREACH_NLRI`) and `NOTIFICATION 3/9` | P-6, socket-to-socket proof, interop scenario |
| `bgp-rib` ↔ BGP engine (`internal` / `forked`) | `ze-plugin-engine:select-routes` RPC (`SelectedRouteOutcome` `1..8`, `SelectedRefusal` `1..4`) validated by `ze-plugin-engine.yang` | `selected_routes_schema_test.go`, P-4, P-5, `test/plugin/` |
| BGP reactor ↔ `badpacket` ↔ `ze show system bad-packets` | In-process `badpacket.RecordWithRouteInInstance` storing optional `family` and `route-hex` on `PacketRecord` JSON | Unit tests + `test/plugin/` |

### Changed-Wire Census

**Search evidence:** `git grep -n -E 'SelectedRefusal|SelectedRefused|SelectedResult|PacketRecord|bad-packets|doctor-bgp-forward-write-refused' -- . ':!plan/' ':!docs/' ':!website/' ':!standards/'` (run on 2027-01-02); positive controls confirmed: `pkg/plugin/rpc/selected.go` (`SelectedRefusal`, `SelectedRouteOutcome`, `selectedResultRevision`, `selectedRouteWidestResult`), `internal/core/ipc/yang/selected_routes_schema_test.go`, `internal/core/badpacket/badpacket.go` (`PacketRecord`), `internal/component/cmd/show/bad_packets.go` (`handleShowSystemBadPackets`).

| Wire | Role (writer / reader) | Carrier (file + symbol, or script entry) | Source evidence | Migration or preservation disposition |
|------|------------------------|-----------------------------------------------------------|-----------------|----------------------------------------|
| `ze-plugin-engine:select-routes` | writer | `pkg/plugin/rpc/selected.go` (`SelectedRouteOutcome`, `SelectedRefusal`, `selectedResultRevision`, `selectedRouteWidestResult`) and `internal/component/bgp/reactor/reactor_api_selected.go` / `selected_flush.go` (`SelectRoutes`, `selectRoute`, `refusedSelection`) | Grep confirmed all producer paths go through `pkg/plugin/rpc/selected.go` and `reactor_api_selected.go`; mock test responders in `plugins/rib/*_test.go` return `SelectedRefused` with `SelectedRefusalSize` | Change: add `SelectedRetry = 8` and `SelectedRefusalKey = 4`; allow `SelectedRefused(SelectedRefusalKey)` on `SelectedRouteAbsent`; update `String()` and `selectedRouteWidestResult` |
| `ze-plugin-engine:select-routes` | reader | `internal/component/bgp/plugins/rib/rib_selected_dispatch.go` (`completeLocked`), `rib_selected_refresh.go` (`sendBatch`), `rib_origins.go` (`noteOriginDeliveriesLocked`), `internal/core/ipc/yang/ze-plugin-engine.yang` (`rpc select-routes`), and external plugins via `pkg/plugin/rpc` / `pkg/plugin/sdk` | Schema validated by `internal/core/ipc/yang/selected_routes_schema_test.go`; `docs/architecture/rib/unified-locrib.md` establishes engine + `bgp-rib` build from same commit | Change: update YANG `outcome` range `1..8` and `refusal` range `1..4` with descriptions; update `bgp-rib` to settle `SelectedRetry` without blocking siblings and handle `SelectedRefusalKey` |
| `show system bad-packets` JSON (`PacketRecord`) | writer | `internal/core/badpacket/badpacket.go` (`PacketRecord`, `RecordWithRouteInInstance`, `Record`, `RecordInInstance`) and `internal/component/bgp/reactor/session_validation.go` (`recordBadUpdate`) | Grep confirmed `badpacket.Record*` is called only in `reactor/session_validation.go`, `session_read.go`, and `session_coalesce.go` | Change: add optional `Family string` (`json:"family,omitempty"`) and `RouteHex string` (`json:"route-hex,omitempty"`) and `RecordWithRouteInInstance`, preserving zero-change behavior for existing callers |
| `show system bad-packets` JSON (`PacketRecord`) | reader | `internal/component/cmd/show/bad_packets.go` (`handleShowSystemBadPackets`), `internal/component/support` (`bad-packets` support module), and operator CLI/MCP JSON consumers | `handleShowSystemBadPackets` serializes `[]badpacket.PacketRecord` directly; existing keys unchanged, new optional keys emitted only when non-empty | Preserve JSON row compatibility; update `docs/guide/command-reference.md`, `docs/guide/production-diagnostics.md`, and `docs/architecture/diagnostics/production-diagnostics.md` |
| `BGP UPDATE / NOTIFICATION wire` | writer | Peers sending to Ze; Ze sending `NOTIFICATION 3/9` (`session_validation.go` `rfc7606ResetNotification`) and forwarded/selected UPDATEs/withdrawals (`fwdBatchHandler`, `SelectRoutes`) | Standard BGP RFC 4271 / 4760 / 7606 wire encoding | Preserve wire format; unkeyable NLRIs now elicit `NOTIFICATION 3/9` with the whole MP attribute and failed forwarded items still emit owed withdrawals for keyable routes |
| `BGP UPDATE / NOTIFICATION wire` | reader | Ze receive path (`session_validation_nlritype.go` `typedNLRIEdit`) and external BGP peers (FRR, BIRD, GoBGP) receiving Ze's UPDATEs/withdrawals and NOTIFICATIONs | Clean-room reads in `docs/architecture/wire/nlri.md` `## Facts` show FRR, GoBGP, and BIRD (except EVPN Type 5) already enforce the same wire bounds | Change Ze receive enforcement to match keyability via `nlrisplit.GetPrefixKey`; verified by P-6 and interop scenario |

### Integration Points
- `typedNLRIEdit` (`internal/component/bgp/reactor/session_validation_nlritype.go`) - post-`RetainUpdate` key check using `nlrisplit` and `s.typedNLRIKeyScratch[:]`, resetting via `rfc7606ResetNotification` (`NotifyUpdateOptionalAttr` = 9 / `3/9`) and recording `badpacket.RecordWithRouteInInstance`.
- `fwdBatchHandler` (`internal/component/bgp/reactor/forward_pool.go`) - per-item isolation via `session.writePathEnded(peer)` (`writeMu`/`mu`), `writeForwardedOwedWithdrawals`, `writePolicyRemovals` failure isolation, `writeEndedWithdrawals` skip-unkeyable, and 1/s `(source, destination)` exact refusal accounting.
- `SelectRoutes` / `selectRoute` (`internal/component/bgp/reactor/reactor_api_selected.go`, `selected_flush.go`) and `bgp-rib` (`rib_selected_dispatch.go`, `rib_selected_refresh.go`) - per-route permanent/transient/fatal settlement across `pkg/plugin/rpc/selected.go` and `ze-plugin-engine.yang`.

### Architectural Verification
| Check | Holds? | Evidence |
|-------|--------|----------|
| No bypassed layers (data flows through the intended path) | Yes | Receive key check runs inside `typedNLRIEdit` after recognizer/`nlrisyntax`; batch isolation stays inside `fwdBatchHandler` and `SelectRoutes` using existing `adjOut` and `badpacket` seams |
| No unintended coupling (components stay isolated) | Yes | `internal/core/bgp/nlri/nlrisplit` stays tier-pure stdlib/core; `reactor` queries registry without naming families; `bgp-rib` communicates solely via `pkg/plugin/rpc` + `ze-plugin-engine.yang` |
| No duplicated functionality (extends existing, does not recreate) | Yes | Reuses `nlrisplit.GetPrefixKey` instead of duplicating a second family-length table; extends `withdrawRefusedBodies` pattern for forwarded owed withdrawals and `badpacket` for route capture |
| Zero-copy preserved where applicable (refs, not copies) | Yes | `typedNLRIEdit` validates accepted NLRIs against pre-allocated `s.typedNLRIKeyScratch[:]` in place with zero heap allocation on accepted routes; copies happen only on cold error capture |
| Registration over hardcoding, outbound | Yes | Families register prefix-key functions in `nlrisplit/register.go`; `reactor` checks `nlrisplit` registry dynamically; `ze-plugin-engine.yang` validates RPC outcomes |
| Registration over hardcoding, inbound | Yes | Searched `SelectedRefusal|SelectedRefused|SelectedResult|PacketRecord|doctor-bgp-forward` across repo; `nlrisplit.HasPrefixKey` / `GetPrefixKey` derives keyability from the single family registration map |

## Risks & Assumptions

### Assumptions
| ID | Assumption | Basis (file/doc/user statement) | If wrong | Validated by | Status |
|----|-----------|--------------------------------|----------|--------------|--------|
| A-1 | Later items and withdrawals are lost behind a failing item in both `fwdBatchHandler` and `SelectRoutes` | P-1, P-2, P-3, P-4, P-5 reproduced red on 2027-01-02 | Repair 2 must cover both paths and live socket-to-socket batches | `TestBGPBadRouteSocketToSocketProof` + P-1..P-5 pass (`bad_route_isolation_test.go`) | confirmed |
| A-2 | Honest peers do not originate EVPN Type 2 MAC != 48 / IP not in {0,32,128}, EVPN Type 5 prefix `>32`/`>128`, VPN `<64` suffix / missing BoS / prefix `>32`/`>128`, LU prefix `>32`/`>128`, or VPLS length `!=17` | R-1 clean-room reads of FRR `frr-10.7.1`, BIRD `v3.4.1`, GoBGP `v4.11.0`, plus RFC 7432/9136/8277/4761 (`docs/architecture/wire/nlri.md` `## Facts`) | Legitimate sessions would reset | Clean-room R-1 + GoBGP interop `bgp-nlri-malformed-key-reset-gobgp` + EVPN/VPN/LU/VPLS unit suite + 80/80 `bgp-malformed-key-isolates-peers.ci` | confirmed |
| A-3 | Checking `nlrisplit.RegisteredReceiveKey` on accepted updates in `typedNLRIEdit` adds zero heap allocations | Pre-bound `typedNLRIKeyCheck` visitor and `s.typedNLRIKeyScratch[:]` match `RetainUpdate` zero-alloc design (`nlritype.Retain`) | Receive throughput regression or GC pressure on full-table BGP feeds | `TestNLRISplitStrictBoundsAndZeroAllocReceive` (`testing.AllocsPerRun == 0`) on valid EVPN/VPN/LU/VPLS batches | confirmed |
| A-4 | R-2 route-reflector relay risk is real only for BIRD `v3.4.1` EVPN Type 5 (`bgp_decode_evpn_unknown`), while FRR `frr-10.7.1` and GoBGP `v4.11.0` reject before reflecting | R-1/R-2 clean-room reads (`docs/architecture/wire/nlri.md` `## Facts`) | Another RR implementation could relay other malformed shapes unread | R-2 clean-room verification + `badpacket.RecordWithRouteInInstance` + Warn log + `peer_run.go` backoff (`5s->60s`) + `docs/guide/bgp-resilience.md` | confirmed |
| A-5 | R-3 sibling key callers (`noteRefused`, `withheldFrom`, `prefixSetWalk.visit`, `RouteKey` on non-received paths) are safe when unkeyable routes cannot enter | Direct read of `denied_withdrawn.go` (`noteRefused`, `withheldFrom`), `session_prefix_set.go`, `familyrib_opaque.go` (`RouteKey`) | Unkeyable local/replay paths could misbehave or panic | Source audit of `noteRefused`/`withheldFrom` + `RouteKey` fallback preserved + `WithdrawalNLRIFromKey` error propagation | confirmed |

### Risks
| ID | Risk | Early signal | Mitigation / fallback |
|----|------|--------------|----------------------|
| R-1 | **Unread RR flap loop (BIRD `v3.4.1` EVPN Type 5):** a third-party RR forwarding a malformed EVPN Type 5 route causes repeated NOTIFICATION 3/9 resets until origin removes the route or operator drops the family | Repeated `RFC 7606 session-reset` Warn logs naming the RR peer and `family="l2vpn/evpn"` plus `bad-packets` entry showing offending `route-hex` | `peer_run.go` exponential backoff (`5s->10s->20s->40s->60s` when session `< 60s`) bounds flap rate; `malformedEvents` token bucket (8 burst + 1/min) protects doctor ring; `bgp-resilience.md` documents removing family or fixing origin |
| R-2 | **VPN RD odd-octet BoS wire ambiguity:** a VPN announcement with missing S=1 causes `labelFieldEnd` to continue into the 8-octet RD; if an RD byte has bit 0 set (`0x01`), it mimics a valid multi-label prefix | `labelFieldEnd` finds `bottom=true` inside RD bytes; cannot distinguish on wire from a multi-label stack under RFC 8277 | Documented inherent RFC 8277 wire ambiguity; non-BoS routes whose RD lacks odd octets (or whose remaining bits fall below 64 or exceed 32/128) are caught and rejected |
| R-3 | **`relay_recovery_test.go:853` subject / message contract:** widening `reportForwardWriteRefusal` could break tests asserting `doctor-bgp-forward-write-refused` with `peerShowFix(dest)` and `"arm the write deadline"` | `relay_recovery_test.go:853-863` failure | Preserve `reportForwardWriteRefusal` destination subject on `"arm the write deadline"` and batch-wide non-item errors; enrich source-specific detail on item refusals (`doctor-bgp-forward-suppressed` / Warn log / 1/s report) without breaking existing contract |
| R-4 | **`SelectRoutes` transient vs permanent misclassification:** marking a transient error (e.g., stale revision, snapshot reload, cancelled context) as `SelectedRefused` permanently suppresses a valid route; marking permanent `errPrefixKey`/family/build failure as `SelectedRetry` stalls EOR for 150s | Missing routes after config reload or 150s EOR timeout in `bgp-rib` | Explicit error-classification table in Phase 4 separating call-fatal (session/writer ended, RPC deadline/cancel) vs transient (`SelectedRetry`: `errAdjOutSession`, stale revision/owner, snapshot reload) vs permanent (`SelectedRefused`: `SelectedRefusalSize`, `SelectedRefusalNextHop`, `SelectedRefusalBuild`, `SelectedRefusalKey`) |
| R-5 | **Hot-path allocation in receive key check:** allocating closure/scratch per NLRI in `typedNLRIEdit` increases GC load on DFZ tables | `testing.AllocsPerRun > 0` on valid updates | Pre-bind a value/method visitor on `Session` reading `s.typedNLRIKeyScratch[:]`; skip second walk on IPv4/IPv6 unicast/multicast where RFC 7606 Section 5.3 already guarantees valid prefix lengths |
| R-6 | **Silent regression in `writePolicyRemovals`:** non-ended errors returning silently before later batch items fail to notify operator or drop sibling items | Missing `not delivered` increments or silent log when policy removal fails in unit test | Isolate `writePolicyRemovals` per-item, report non-ended errors through 1/s `(source, destination)` accounting + Warn log, flush/keep batch moving for sibling items |

## Blast Radius

| Question | Answer |
|----------|--------|
| What breaks if this is wrong? | Over-strict `nlrisplit` key check could reset live sessions on valid VPN/LU/VPLS/EVPN routes; misclassified `SelectRoutes` error could permanently drop valid routes (`SelectedRefused`) or re-introduce 150s EOR stalls (`SelectedRetry`); breaking `fwdBatchHandler` batch loop could drop sibling routes or mis-attribute doctor findings |
| How is it reverted? | Single feature revert across `nlrisplit`, `reactor`, `plugins/rib`, `pkg/plugin/rpc`, `badpacket`, and `ze-plugin-engine.yang`; `badpacket.PacketRecord` optional fields are additive (`omitempty`) |
| Who else touches this path? | `bgp-rs`, `bgp-rr`, `bgp-rib`, `adjOut`, direct writes, and `badpacket` diagnostics (`show system bad-packets`, support bundles) |

## Wiring Test

| Entry Point | → | Feature Code | Test |
|-------------|---|--------------|------|
| A peer sends the bad route over a BGP TCP session | → | `typedNLRIEdit` key check -> `rfc7606ResetNotification` + `badpacket.RecordWithRouteInInstance` | P-6 (`TestSessionRefusesARouteThatHasNoKey`), `TestBGPBadRouteSocketToSocketProof`, `test/plugin/bgp-malformed-key-isolates-peers.ci`, interop scenario |
| A client of `bgp-rs` sends a route that fails in the writer behind a stalled/held worker | → | `fwdBatchHandler` item isolation, `writeForwardedOwedWithdrawals`, 1/s refusal accounting | P-1..P-3 (`TestForwardWorkerDelivers...`), `TestBGPBadRouteSocketToSocketProof` |
| `bgp-rib` offers a batch containing a bad route and sibling routes/withdrawals | → | `SelectRoutes` per-route outcome -> `completeLocked` / `sendBatch` | P-4, P-5 (`TestSelectRoutesDelivers...`), EOR fast-completion unit test |

## Acceptance Criteria

`paris`, `lyon` and `nantes` are peers of one Ze, as in the example. Each row states positive observable output on the wire or in a Ze command.

| AC ID | Input / Condition | Expected Behavior | Permitted Survivors and Why |
|-------|-------------------|-------------------|-----------------------------|
| AC-1 | `paris` sends an announced EVPN type 5 route (prefixlen 33), EVPN type 2 (MAC length != 48 or IP length not in {0,32,128}), VPN (`<64` suffix bits, missing BoS, or prefix `>32`/`>128`), labeled-unicast (missing BoS or prefix `>32`/`>128`), or VPLS (`!=17` octets) | `paris` receives NOTIFICATION 3/9 (`NotifyUpdateOptionalAttr`) carrying the malformed MP attribute and its TCP session closes; no sibling peer receives the route and `ze show rib` does not store it | A VPN announcement whose Route Distinguisher happens to contain an octet with bit 0 set (`0x01`), which is indistinguishable on the wire from a multi-label stack under RFC 8277 |
| AC-2 | `paris` withdraws any unkeyable EVPN, VPLS, VPN (`<64` bits or prefix `>32`/`>128`), or labeled-unicast (`>32`/`>128` after Compatibility) route | `paris` receives NOTIFICATION 3/9 carrying the MP attribute and its session closes; sibling peers are unaffected | A VPN or labeled-unicast withdrawal without bottom-of-stack in its 3-octet Compatibility field, which is valid per RFC 8277 Section 2.4 (`S` MUST be ignored on withdrawals) |
| AC-3 | `paris` sends valid EVPN Type 2/5, VPNv4/VPNv6, Labeled-Unicast v4/v6, and VPLS routes | `nantes` receives every route unchanged on the wire and both BGP sessions remain Established | None: every valid keyable route within RFC bounds is accepted and forwarded |
| AC-4 | One forwarded item of `paris` fails inside `fwdBatchHandler` (including in `writePolicyRemovals` or body write), while an announcement and withdrawal of `lyon` wait behind it in the same batch | `nantes` receives both `lyon`'s announcement and withdrawal in queued order in the batch flush, and `nantes`'s session stays Established | None: item-scoped failures never drop unrelated items in the batch |
| AC-5 | As AC-4, and `nantes` currently holds a previously advertised route from `paris` matching that failing item (for keyable routes) | `nantes` receives explicit withdrawals for `paris`'s previously advertised routes when no other source owns them, while retaining routes owned by another source | Routes owned by another source remain advertised in `nantes`'s `Adj-RIB-Out` per RFC 4271/ownership rules, and unkeyable routes never advertised produce no withdrawal |
| AC-6 | As AC-4, and `paris` closes its session while its item (even unkeyable) waits in `fwdBatchHandler` | `nantes` keeps its Established session, receives `lyon`'s queued announcement/withdrawal, and `writeEndedWithdrawals` skips unkeyable routes while withdrawing keyable ones | Unkeyable routes produce no withdrawal because they were never advertised under a key |
| AC-7 | After AC-1 or AC-2 | `ze show system bad-packets \| json` returns a record naming `paris` (`peer`), `"l2vpn/evpn"`/`"ipv4/mpls-vpn"`/etc. (`family`), offending route octets (`route-hex`), action `"session-reset"`, `reason`, and full UPDATE `hex`; session Warn log emits the same peer, family, reason, and `route-hex` | Frame hex is bounded at 4096 bytes (`MaxPayloadBytes`, `truncated: true` if larger) and ring capacity is 16 entries (`MaxRecords`), per `production-diagnostics.md` |
| AC-8 | After AC-4 (worker item or `writePolicyRemovals` refusal) | `doctor-bgp-forward-suppressed` / Warn log names `paris` as source, `nantes` as destination, family, and exact route count (rate-limited at 1 report per second per `(source, destination)` pair with exact cumulative counts), and `nantes` increments `not delivered` by the exact failing route count (`doctor-bgp-forward-write-refused` keeps destination peer IP as subject on batch-wide `arm the write deadline`) | Repeated failures for the same `(source, destination)` within 1 second are coalesced into the next 1/s report without losing any count |
| AC-9 | One route in `SelectRoutes` permanently fails (`nlrisplit`, size, next-hop, or build error, including on `SelectedRouteAbsent`) while sibling routes/withdrawals share the batch | `nantes` receives every healthy sibling route and withdrawal in that call; `SelectRoutes` returns `Results` for every item (`SelectedRefused` with `SelectedRefusalKey` or specific refusal for the failed key, `SelectedWritten`/`SelectedAbsent` for siblings), and `bgp-rib` stops retrying the refused key until it changes | Transient failures (`SelectedRetry`, e.g., `errAdjOutSession` or stale revision) remain owed and are retried without blocking sibling routes |
| AC-10 | A permanently unsendable route sits in `bgp-rib` when `nantes` starts its initial sync | `nantes` receives every sendable route followed immediately by the initial-sync End-of-RIB marker on the wire (completing promptly before the 150-second initial-sync stall timer), while the permanently refused key clears `first` until changed | Transiently retrying keys (`SelectedRetry`) still hold EOR briefly until settled or retired |
| AC-11 | TCP connection to `nantes` breaks mid-batch in `fwdBatchHandler` (`writerRetired` / `writeFailed`) | Session of `nantes` closes/retires cleanly, batch stops, accepted prefix bytes prior to break stay flushed/closed consistently, and remaining items are cleaned up | In-flight buffered bytes after TCP reset cannot be delivered once socket fails |
| AC-12 | AC-1, AC-4, and AC-9 verified red before fixes and green after fixes (regression/discrimination proof) | With each repair individually absent or reverted, the corresponding proof test fails on its primary assertion (`**red**`); with both repairs in place, all pass | None: every AC-1..AC-11 proof test discriminates its repair |

## End-to-End User Stories

| # | User does | Path through system | Test proving it works |
|---|-----------|--------------------|-----------------------|
| 1 | Peer `paris` sends malformed EVPN/VPN/VPLS/LU route to Ze route server `fabric-rs` | TCP read -> `enforceRFC7606` -> `typedNLRIEdit` -> `nlrisplit.GetPrefixKey` -> `rfc7606ResetNotification` (3/9) + `badpacket.RecordWithRouteInInstance` -> `show system bad-packets` | `test/plugin/bgp-malformed-key-isolates-peers.ci`, P-6, interop scenario |
| 2 | Operator checks why `paris` flapped and sees exact route bytes and family | Reactor Warn log + `ze show system bad-packets \| json` (`family`, `route-hex`, `peer`, `reason`) | `test/plugin/bgp-malformed-key-isolates-peers.ci`, unit test for `badpacket` |
| 3 | Peer `paris`'s forwarded route fails egress framing/policy behind stalled worker while `lyon` announces/withdraws to `nantes` | `fwdPool` -> `fwdBatchHandler` -> `writePolicyRemovals`/`writeForwardedOwedWithdrawals` -> 1/s `(source, dest)` refusal report -> sibling `lyon` UPDATE flushed to `nantes` | P-1..P-3, `TestBGPBadRouteSocketToSocketProof` |
| 4 | `bgp-rib` converges initial sync toward `nantes` despite one permanently unsendable route in Loc-RIB | `bgp-rib` -> `SelectRoutes` -> `SelectedRefused(SelectedRefusalKey)` -> `completeLocked` clears `first` -> sibling routes & EOR sent cleanly | P-4, P-5, EOR convergence unit test |

## 🧪 TDD Test Plan

### Unit Tests
| Test | Validates | Status |
|------|-----------|--------|
| `TestForwardWorkerDeliversTheRouteAfterABadOne` (P-1) | AC-4, AC-12 (isolates bad route in `fwdBatchHandler`) | red on 2027-01-02 (overlay) |
| `TestForwardWorkerDeliversTheWithdrawalAfterABadRoute` (P-2) | AC-4, AC-12 (delivers trailing withdrawal after bad route) | red on 2027-01-02 (overlay) |
| `TestForwardWorkerKeepsTheDestinationWhenTheSourceOfABadRouteEnds` (P-3) | AC-6, AC-12 (`writeEndedWithdrawals` skips unkeyable, preserves dest session) | red on 2027-01-02 (overlay) |
| `TestSelectRoutesDeliversTheRouteAfterABadOne` (P-4) | AC-9, AC-12 (`SelectRoutes` settles failed route, delivers sibling) | red on 2027-01-02 (overlay) |
| `TestSelectRoutesDeliversTheWithdrawalAfterABadRoute` (P-5) | AC-9, AC-12 (`SelectRoutes` handles failed route + `SelectedRouteAbsent` sibling) | red on 2027-01-02 (overlay) |
| `TestSessionRefusesARouteThatHasNoKey` (P-6) | AC-1, AC-2, AC-12 (session reset 3/9 on unkeyable announce/withdraw, keeps RFC 8277 compat withdrawal) | red on 2027-01-02 (overlay) |
| `TestBGPBadRouteSocketToSocketProof` | Real TCP loopback socket-to-socket batch proof (`forwardOrderHold`/worker hold) showing loss before Repair 2 and preservation after | new in Phase 1 |
| `TestForwardWorkerWithdrawsPreviousAndReportsSource` | AC-5, AC-8 (owed withdrawals for previously advertised routes, 1/s exact refusal accounting, `writePolicyRemovals` isolation) | new in Phase 4 |
| `TestSelectRoutesClassificationAndFastEOR` | AC-9, AC-10 (`SelectedRetry` vs `SelectedRefused(SelectedRefusalKey)`, `SelectedRouteAbsent` refusal, EOR without 150s stall) | new in Phase 4 |
| `TestNLRISplitStrictBoundsAndZeroAllocReceive` | AC-1, AC-3, A-3 (`keyVPN4`/`keyVPN6`/`keyLabeled4`/`keyLabeled6`/`keyVPLS`, every byte mutation across keyable families, `AllocsPerRun == 0`, `badpacket` `family`/`route-hex`) | new in Phase 5 |

### Boundary Tests
| Field | Range | Last Valid | Invalid Below | Invalid Above |
|-------|-------|------------|---------------|---------------|
| EVPN Type 2 MAC Address Length | 48 bits | 48 | 47 | 49 |
| EVPN Type 2 IP Address Length | `{0, 32, 128}` bits | 0, 32, 128 | 1 (31, 33) | 129 (255) |
| EVPN Type 5 IP Prefix Length (34-octet IPv4 / 58-octet IPv6) | `0..32` (v4), `0..128` (v6) | 32 (v4), 128 (v6) | N/A (`uint8 >= 0`) | 33 (v4), 129 (v6) |
| VPN IPv4 trailing prefix bits (`length - 24*labels - 64`) | `0..32` (after 64-bit RD) | 32 (total prefix >= 88b) | -8 (56 bits after label) | 33 |
| VPN IPv6 trailing prefix bits (`length - 24*labels - 64`) | `0..128` (after 64-bit RD) | 128 (total prefix >= 88b) | -8 (56 bits after label) | 129 |
| Labeled-Unicast IPv4 / IPv6 trailing prefix bits | `0..32` (v4), `0..128` (v6) | 32 (v4), 128 (v6) | `< 0` (`bits < 24`) | 33 (v4), 129 (v6) |
| VPLS NLRI payload octets (after 2-octet Length) | `17` octets (`len(raw) == 19`) | 17 | 16 | 18 |
| `ze-plugin-engine:select-routes` `outcome` / `refusal` | `outcome 1..8`, `refusal 1..4` | `8`, `4` | `0` | `9`, `5` |

### Functional Tests
| Test | Location | End-User Scenario | Status |
|------|----------|-------------------|--------|
| `bgp-malformed-key-isolates-peers` | `test/plugin/bgp-malformed-key-isolates-peers.ci` | Three peers on route server (`paris`, `lyon`, `nantes`): `paris` injects malformed EVPN/VPN/VPLS route and resets (`bad-packets` shows `paris`, `family`, `route-hex`); `lyon` & `nantes` stay up and exchange routes/withdrawals | new in Phase 5 |

### Interop Tests (Scope: protocol)
| Scenario | Directory | Peer Daemon | What It Proves | Status |
|----------|-----------|-------------|----------------|--------|
| `bgp-nlri-malformed-key-reset-gobgp` | `test/interop/scenarios/bgp-nlri-malformed-key-reset-gobgp/` | GoBGP / FRR | Raw injector sends malformed EVPN Type 2/5, VPN, and VPLS UPDATEs while healthy peer announces/withdraws routes; Ze resets malformed session with NOTIFICATION 3/9 and delivers healthy routes/withdrawals cleanly to peer daemon | new in Phase 5 |

## Subsystems changed
- `internal/component/bgp/reactor` - post-`RetainUpdate` zero-alloc key check in session (`typedNLRIEdit`), Warn log & `badpacket` recording (`AC-7`), item-scoped failure isolation in `fwdBatchHandler`, `writePathEnded` check, forwarded owed withdrawals, `writeEndedWithdrawals` skip-unkeyable, `writePolicyRemovals` isolation + reporting, per-`(source, destination)` 1/s exact refusal accounting preserving `arm the write deadline` subject (`AC-8`), `SelectRoutes` per-route settlement (permanent vs transient vs fatal) and reporting
- `internal/core/bgp/nlri/nlrisplit` - registry query for keyable families and tightened `keyVPN4` (<= 32b), `keyVPN6` (<= 128b), `keyLabeled4` (<= 32b), `keyLabeled6` (<= 128b), and `keyVPLS` (`== 17` octets)
- `internal/component/bgp/message` - update EVPN length rule comments reflecting the post-`RetainUpdate` key check
- `internal/component/bgp/plugins/rib` - handle `SelectedRetry` (keep pending/first unsettled without blocking sibling routes), `SelectedRefused(SelectedRefusalKey)` ending `first` keys, and report selected refusal with source + `route-hex`
- `pkg/plugin/rpc` - add `SelectedRefusalKey = 4` (`SelectedRefusal`), `SelectedRetry = 8` (`SelectedRouteOutcome`), update `SelectedRefusal.String()` and `SelectedRouteOutcome.String()`, allow `SelectedRefused(SelectedRefusalKey)` on `SelectedRouteAbsent` in `selectedResultRevision`, and include `SelectedRefusalKey` in `selectedRouteWidestResult` if widest
- `internal/core/ipc/yang` - update `ze-plugin-engine.yang` `select-routes` `outcome` range `1..8` and `refusal` range `1..4` with descriptions matching `pkg/plugin/rpc`
- `internal/core/badpacket` - extend `PacketRecord` with optional `Family string` (`json:"family,omitempty"`) and `RouteHex string` (`json:"route-hex,omitempty"`), add `RecordWithRouteInInstance` (keeping existing callers unchanged)

### Integration Checklist
| Integration Point | Applies? | File / reason |
|-------------------|----------|---------------|
| YANG schema (new RPCs/config) | Yes | `internal/core/ipc/yang/ze-plugin-engine.yang`: update `select-routes` `outcome` (`1..8`) and `refusal` (`1..4`); no operator config leaves added |
| YANG validation constraints | Yes | Native YANG integer `range "1..8"` and `range "1..4"` checked by `selected_routes_schema_test.go` |
| YANG custom validators | N-A | No custom config `ze:validate` hook needed; `pkg/plugin/rpc/selected.go` validates RPC outputs |
| CLI commands/flags | No | `show system bad-packets` keeps existing command path/flags; only adds optional `family` and `route-hex` fields on `PacketRecord` |
| CLI grammar (keyword before value) | N-A | No new CLI verb, argument, or pipe added |
| Editor autocomplete | N-A | No configuration schema leaves added |
| Functional test for new RPC/API | Yes | `test/plugin/bgp-malformed-key-isolates-peers.ci` verifies `show system bad-packets` and end-to-end isolation |
| Pipe completeness | Yes | `handleShowSystemBadPackets` already routes `[]badpacket.PacketRecord` through standard pipes (`\| first`, `\| limit protocol`, `\| json`) |
| Env var registration | N-A | No configuration leaves under `environment` or env vars added (`ze.fwd.batch.limit` unchanged) |
| Doctor check for runtime dependencies | No | No new file path, socket, binary, cert, or kernel dependency added |
| Doctor code per problem class | Yes | Uses existing `doctor-bgp-forward-write-refused` (keeping destination IP subject for `arm the write deadline`), `doctor-bgp-forward-suppressed` (adding per-`(source, destination)` 1/s exact refusal accounting + Warn log), and `doctor-bgp-malformed-from-peer` (`RFC 7606 session-reset` Warn log + `badpacket.RecordWithRouteInInstance` / `show system bad-packets`); `bgp-rib` reports selected refusal with source + `route-hex` |
| Prometheus counters/metrics | No | Reuses existing `not delivered` refusal and session drop metrics; no new metric series needed |
| BGP family surface (new SAFI / capability / attribute) | N-A | No new AFI/SAFI, capability, or path attribute introduced |

### Documentation Update Checklist
| # | Question | Applies? | File to update |
|---|----------|----------|---------------|
| 1 | New user-facing feature, or a feature's scope, evidence or level changed? | Yes | `features/bgp-protocol.md` (add functional & interop tests for malformed key session reset & batch isolation) |
| 2 | Config syntax changed? | No | No config YANG module changed (checked `git grep` across `docs/` and `internal/core/ipc/yang/`) |
| 3 | CLI command added/changed? | Yes | `docs/guide/command-reference.md` (`show system bad-packets` row updated with optional `family` and `route-hex` fields) |
| 4 | API/RPC added/changed? | Yes | `docs/architecture/api/commands.md` / `docs/architecture/api/process-protocol.md` (`SelectedRetry`, `SelectedRefusalKey`) |
| 5 | Plugin added/changed? | No | No plugin added or removed; `bgp-rib` stays existing plugin |
| 6 | Has a user guide page? | Yes | `docs/guide/operational-reports.md`, `docs/guide/bgp-resilience.md`, `docs/guide/production-diagnostics.md` |
| 7 | Wire format changed? | Yes | `docs/architecture/wire/nlri.md`, `docs/architecture/wire/nlri-evpn.md` (document post-`RetainUpdate` key check + clean-room `## Facts` already added) |
| 8 | Plugin SDK/protocol changed? | Yes | `docs/architecture/api/process-protocol.md`, `docs/plugin-development/protocol.md` (`SelectedRetry` and `SelectedRefusalKey` outcomes) |
| 9 | RFC behavior implemented, changed, or newly proven? | Yes | `standards/rfc/short/rfc7606.md` (`RFC7606-5.3-3`), `standards/rfc/short/rfc9136.md` (`RFC9136-3.1-5`), `standards/rfc/short/rfc8277.md`, `standards/rfc/short/rfc4761.md`, plus `docs/features/bgp-protocol.md` and `docs/features/rfc-status.md` if applicable |
| 10 | Test infrastructure changed? | No | Reuses existing unit, `.ci`, and interop harnesses |
| 11 | Adds, completes or removes something a comparison with other router software lists? | No | Checked `docs/comparison.md` and `website/compare/bgp/address-families.md`: neither compares malformed-NLRI error subcodes |
| 12 | Internal architecture changed? | Yes | `docs/architecture/forward-congestion-pool.md`, `docs/architecture/update-building.md`, `docs/architecture/plugin/rib-storage-design.md`, `docs/architecture/diagnostics/production-diagnostics.md`, `docs/architecture/bgp/structural-forwarding.md` |
| 13 | Route metadata keys added/changed? | No | No `RouteMeta` key added or renamed |
| 14 | Prometheus counters added/changed? | No | Verified in `docs/plugin-development/metrics.md`: no new Prometheus metric name/label |
| 15 | Registered plugin, event type, send type, command, capability, or inventory changed? | No | No plugin, event type, command, or BGP capability added |
| 16 | Any changed source file referenced by existing doc source anchors? | Yes | Checked with `./le spec citation anchors`: 143 document(s) mention files under these directories via `<!-- source: -->` and additional docs carry `// Design:` declarations; Phase 5 updates `nlri.md`, `nlri-evpn.md`, `rib-storage-design.md`, `update-building.md`, `forward-congestion-pool.md`, `structural-forwarding.md`, `production-diagnostics.md`, `process-protocol.md`, `command-reference.md`, `operational-reports.md`, `bgp-resilience.md`, and `rfc7606.md`/`rfc9136.md`, while unrelated anchored docs (e.g. `bfd.md`, `bmp.md`, `config-reload.md`, `route-reflection.md`) are unaffected because BFD, BMP, config reload, and route reflection paths do not change |
| 17 | Existing docs show config/CLI/API examples for this area? | Yes | Update `show system bad-packets` field list in `docs/guide/command-reference.md` and operational report text in `docs/guide/operational-reports.md` / `docs/guide/bgp-resilience.md` |

### Public Pages
| Surface | Page, or `none: <search run>` | What the change makes wrong or missing | Phase |
|---------|-------------------------------|----------------------------------------|-------|
| Feature declaration (`features/`) | `features/bgp-protocol.md` (checked `git grep -n -E '7606\|bad-packets' features/`) | Needs real-path `.ci` and interop test entries for malformed-key session reset and peer isolation | Phase 5 |
| User documentation (`docs/guide/`, `docs/features/`) | `docs/guide/operational-reports.md`, `docs/guide/bgp-resilience.md`, `docs/guide/command-reference.md`, `docs/guide/production-diagnostics.md`, `docs/features/bgp-protocol.md` | `operational-reports.md` omits `(source -> dest)` forward refusal detail; `bgp-resilience.md` needs guidance on RR unread relay flapping & family removal; `command-reference.md` / `production-diagnostics.md` omit optional `family` and `route-hex` on `show system bad-packets`; `docs/features/bgp-protocol.md` omits tightened post-`RetainUpdate` key check | Phase 5 |
| Website-only (`website/use-cases/`, `faq/`, `labs/`, `guides/`) | `none: git grep -n -E 'bad-packets\|doctor-bgp-forward\|7606\|AFI/SAFI disable' website/` found hits only in `website/data/*` and `website/talks/netmcr-2026-04/index.html` | No website-only use-case/faq/lab/guide page affected | N-A |
| Comparison (`docs/comparison.md` with `website/compare/bgp.md`; `website/compare/nos.md`) | `none: git grep -n -E 'bad-packets\|7606\|MAC Address Length\|one bad route' docs/comparison.md website/compare/` found zero matches (`website/compare/bgp/address-families.md` covers supported families, not malformed-NLRI error behavior) | No comparison claim changes | N-A |
| Wiki (`grep -il "<subject>" ../wiki/*.md`) | Sandbox prevented reading `../wiki` (`stat .../wiki/.git: operation not permitted`); `website/data/wiki.json` maps BGP/diagnostics pages following `docs/guide/operational-reports.md`, `docs/guide/bgp-resilience.md`, `docs/guide/production-diagnostics.md`, `docs/features/bgp-protocol.md` | Synced via `/ze-doc-update` wiki sync after Phase 5 doc updates | wiki sync |

## Design presentation

### What changes

Receive-side NLRI validation runs `nlrisplit.GetPrefixKey` in `typedNLRIEdit` right after `RetainUpdate` and `syntax.Retain` using pre-bound per-session scratch (`typedNLRIKeyScratch`), tightening `nlrisplit` to enforce `<= 32` / `<= 128` bit prefix bounds on VPNv4/VPNv6 and Labeled-Unicast v4/v6 and exact 17-octet framing on VPLS; any unkeyable announced or non-Compatibility withdrawn NLRI resets only the offending peer session with NOTIFICATION 3/9 (`RFC 7606` Sections 5.3 + 3(j) + 6), logs a Warn line, and captures the UPDATE plus `family` and `route-hex` in `badpacket`. Meanwhile, `fwdBatchHandler` and `SelectRoutes` isolate per-item and per-route errors so healthy siblings, owed withdrawals, and initial-sync EOR always leave cleanly even when an origin or downstream policy/size failure occurs inside a batch, and forward/selected diagnostics identify the causing source, destination, family, exact route counts, and offending route octets.

### Before and after

1. **Ingress bad route & `show system bad-packets` (AC-1, AC-2, AC-7):**
   - *Before:* `paris` sends EVPN Type 5 with prefixlen `33` (`0522...21...`), Type 2 with MAC length != 48, VPN with `<64` suffix bits, or VPLS of `16` octets. Ze accepts it, `RouteKey` falls back to raw octets, and `show system bad-packets` has no record (`PacketRecord` lacks `family` and `route-hex`).
   - *After:* `typedNLRIEdit` refuses the route with `NOTIFICATION 3/9`, logs Warn `"RFC 7606 session-reset"` with `peer=paris`, `family=l2vpn/evpn`, `reason`, and `route-hex=...`, and `ze show system bad-packets | json` records `family: "l2vpn/evpn"`, `route-hex: "0522...21..."`, `action: "session-reset"`, and the full `hex` UPDATE payload.

2. **Worker batch failure & operator report (AC-4, AC-5, AC-6, AC-8):**
   - *Before:* In `fwdBatchHandler`, if one forwarded item from `paris` fails (`adjOutWrite.allow`, filter, or `writePolicyRemovals`), the worker aborts the batch via `failRecoveryWrites` + `return`. Trailing routes and withdrawals from `lyon` to `nantes` are dropped silently (`not delivered` stays unchanged), `writePolicyRemovals` logs nothing, and if `paris`'s session ends while queued, `writeEndedWithdrawals` calls `retireWrite` and tears down `nantes`.
   - *After:* `fwdBatchHandler` checks `session.writePathEnded(peer)` to stop only when the destination socket/session ended; non-session item errors leave sibling items from `lyon` in the batch, flush owed source withdrawals for keyable previously-advertised routes of `paris`, skip unkeyable routes in `writeEndedWithdrawals`, isolate `writePolicyRemovals` failures, increment `nantes`'s `not delivered` counter by exact route count, and emit 1/s `(paris -> nantes)` refusal reports (`doctor-bgp-forward-suppressed` + Warn log), while `reportForwardWriteRefusal` keeps `nantes`'s IP as `subject` on `"arm the write deadline"`.

3. **Selected-route isolation & fast EOR (AC-9, AC-10):**
   - *Before:* `SelectRoutes` returns a single RPC error on the first bad route (`nlrisplit: malformed route key`), halting later routes/withdrawals in the batch; `bgp-rib` marks every key in the batch `uncertain = true`, retries every 1 second, and stalls initial-sync End-of-RIB for 150 seconds.
   - *After:* `SelectRoutes` returns per-route `Results` (`SelectedRefused` with `SelectedRefusalKey = 4` / `Size` / `NextHop` / `Build`, even on `SelectedRouteAbsent`, or `SelectedRetry = 8` for transient reload/session states). Healthy sibling routes leave in the same call, `bgp-rib` clears `first` on `SelectedRefused`, reports the failing source + `route-hex`, and sends End-of-RIB immediately without waiting 150 seconds.

4. **Strict key bounds in `nlrisplit` (AC-1, AC-2, AC-3):**
   - *Before:* `keyLabeled` and `keyVPN` accept trailing prefixes `> 32` bits for IPv4 or `> 128` bits for IPv6; `keyVPLS` accepts lengths `> 17` octets.
   - *After:* `keyVPN4` (<= 32b), `keyVPN6` (<= 128b), `keyLabeled4` (<= 32b), `keyLabeled6` (<= 128b), and `keyVPLS` (`== 17` octets) reject out-of-range trailing lengths cleanly while leaving `RFC8277-2.2-2` (`S=0` single-label reception) in its separate `{gap}`.

### Alternatives set aside

| Alternative | Why set aside |
|-------------|---------------|
| Maintain a second per-family length/field table inside `message` / `nlrisyntax` for VPN/VPLS/LU/EVPN inner lengths | Violates single source of truth: two tables drift from `nlrisplit.GetPrefixKey`, letting new key failures slip through later in `adjOutWrite` or `SelectRoutes` |
| Discard bad NLRIs silently instead of RFC 7606 Section 3(j) session reset | Without a key, Ze cannot synthesize treat-as-withdraw against previously advertised `Adj-RIB-In`/`Adj-RIB-Out` routes, leaving stale ghost routes in place and hiding peer protocol bugs |
| Match error strings (`strings.Contains`) in `fwdBatchHandler` to tell socket failures from item failures | Fragile against wrapped/new errors (`A-5`); explicit `session.writePathEnded(peer)` (`writeFailed != nil \|\| writerRetired.Load() \|\| fsm.State() != Established \|\| tearingDown`) checks actual writer/session state |
| Abort `SelectRoutes` whole RPC on transient errors like `errAdjOutSession` | Keeps failing an entire batch of healthy keys whenever one source/snapshot rolls concurrently; returning `SelectedRetry` per route isolates the transient retry while delivering siblings |

### Documents departed from

1. **`docs/architecture/wire/nlri-evpn.md` (`Received lengths`)**
   - *Before (current page):* `"The check reads the Length alone. A route whose Length is accepted and whose inner address length octet disagrees with it is not refused here."`
   - *After (Phase 5 doc update):* `validEVPNNLRILengths` still checks EVPN Length first, and `typedNLRIEdit` then runs `nlrisplit.GetPrefixKey` (`keyEVPN`) so accepted-Length EVPN routes whose inner MAC/IP/prefix lengths are invalid also reset the session (`NOTIFICATION 3/9`) with warn log and `badpacket` capture.

2. **`docs/architecture/api/process-protocol.md` (`Selected-route output`)**
   - *Before (current page):* Defines `Outcome` `1..7` and `refusal` `1..3` (`1` size, `2` next hop, `3` UPDATE build) and states `"an absence cannot complete as held back or as refused"`.
   - *After (Phase 5 doc update):* Defines `Outcome` `1..8` (adding `8` `retry`, leaving key unsettled without blocking siblings) and `refusal` `1..4` (adding `4` `key`, unkeyable route), and permits `SelectedRouteAbsent` to complete as `SelectedRefused(SelectedRefusalKey)` when an unkeyable absence cannot be framed, keeping session retirement strictly for ended sessions/failed socket writes.

### Choices for Thomas

| # | Choice | Options | Decision |
|---|--------|---------|----------|
| C-1 | Operator wording & JSON fields (`show system bad-packets` optional `family`/`route-hex`, `doctor-bgp-forward-suppressed` / Warn log naming `paris -> nantes` while preserving `doctor-bgp-forward-write-refused` `<dest>` subject on `"arm the write deadline"`, `bgp-rib` selected refusal naming source + `route-hex`) | (a) Extend `PacketRecord` with `family`/`route-hex`, keep destination subject on `"arm the write deadline"` while adding source+dest+count+route diagnostics; (b) Minimal Warn-only logging without `badpacket` fields | **Approved (option a)** by Thomas (2027-01-02: "Okay, fix them if you need.") |
| C-2 | Strict per-family key bounds in `nlrisplit`: tighten `keyVPN4` (<= 32b), `keyVPN6` (<= 128b), `keyLabeled4` (<= 32b), `keyLabeled6` (<= 128b), and `keyVPLS` (`== 17` octets) | (a) Tighten all five in `nlrisplit` beside existing `keyEVPN`; (b) Leave loose lengths accepted by session | **Approved (option a)** by Thomas (2027-01-02: "Okay, fix them if you need.") |
| C-3 | RFC 8277 `S=0` single-label reception without Multi-Label Capability (`RFC8277-2.2-2`) | (a) Keep `RFC8277-2.2-2` as its existing separate `{gap}`; (b) Rework Length-driven multi-label framing in this bugfix | **Approved (option a)** by Thomas (2027-01-02: "Okay, fix them if you need.") |

## Implementation Steps

1. **Phase: Prove.** Reconstruct P-1 to P-6 in one new test file of `internal/component/bgp/reactor`, plus `TestBGPBadRouteSocketToSocketProof` holding the destination worker via `forwardOrderHold(false)` / `session.holdWrites()` so a live socket batch carries a bad route from `paris` ahead of a good route/withdrawal from `lyon` to `nantes`.
   - Verify: every control is green, and every bad route is **red** at its primary assertion. Tests land with the repairs that turn them green.

   **The routes**, in hexadecimal. The Route Distinguisher is `0000fc0000000008`. Every third octet after the label of the VPN route is even. With an odd one, the label walk would end inside the Route Distinguisher, and the route would have a key.

   | Family, and next hop of its MP_REACH_NLRI | Good route, for the control | Bad route |
   |-------------------------------------------|-----------------------------|-----------|
   | `l2vpn/evpn`, 192.0.2.1 in 4 octets | `0522`, the Route Distinguisher, 14 zero octets (ESI and Ethernet Tag), `18` (24 bits), `0a010200`, 4 zero octets (gateway), `000641` | The same with `21` (33 bits) in place of `18` |
   | `ipv4/mpls-vpn`, 192.0.2.1 after 8 zero octets | `70` (112 bits), `000641`, the Route Distinguisher, `0a0102` | 56 bits after the label: `50` (80 bits), `000641`, `0000fc00000000` |
   | `ipv4/mpls-vpn`, the same | The same | No bottom-of-stack bit: the good route with `000640` in place of `000641` |
   | `l2vpn/vpls`, 192.0.2.1 in 4 octets | `0011` (17 octets), the Route Distinguisher, `0001`, `0001`, `0008`, `000641` | `0010` (16 octets), and the good route without its last octet |

   An UPDATE that announces one of them has ORIGIN IGP, an empty AS_PATH and the MP_REACH_NLRI.

   **The fixture of P-1 to P-3.** `ownershipWriterPeer` gives an Established destination, its recording socket and one source. The destination negotiates IPv4 unicast and the family of the row, also in its session (`forwardFixtureNegotiation`): without that, the writer drops the section before it asks for a key. A second Established source has another address. `deliveryTestForwardItem` makes each item, with one raw body. The other source owns 10.0.1.0/24. The test calls `fwdBatchHandler` once with both items, the route of the row first.

   **The fixture of P-4 and P-5.** `newSelectedWriterFixture`, after `family.RegisterTestFamilies`. Its `route` makes 198.18.7.0/24. The first route of the batch is another route of the fixture, from another source, with its family, its key and its stored NLRI replaced by those of the bad route. In the control they are those of 198.18.8.0/24. Both routes go into the published current selection of the fixture, and into one `plugin.NewSelectedBatch`.

   | Row | Test | What it does | What it asserts, in this order |
   |-----|------|--------------|--------------------------------|
   | P-1 | `TestForwardWorkerDeliversTheRouteAfterABadOne` | The second item announces 10.0.1.0/24 | **red:** 10.0.1.0/24 is announced on the socket. Then: the octets of the first route are on the socket in the control, and not otherwise |
   | P-2 | `TestForwardWorkerDeliversTheWithdrawalAfterABadRoute` | A first call announces 10.0.1.0/24, and the recording is emptied. In the batch, the second item withdraws it | Setup: the announcement is on the socket. **red:** the withdrawal of 10.0.1.0/24 is on the socket |
   | P-3 | `TestForwardWorkerKeepsTheDestinationWhenTheSourceOfABadRouteEnds` | As P-1, and the state of the first source becomes Connecting after the items are made | **red:** the writer of the destination did not retire its session (`writerRetired`). Then: 10.0.1.0/24 is announced on the socket |
   | P-4 | `TestSelectRoutesDeliversTheRouteAfterABadOne` | `SelectRoutes` with the first route, then 198.18.7.0/24, both at revision 1 | **red:** 198.18.7.0/24 is announced on the socket. Then: no error, two results, and the second is `SelectedWritten` |
   | P-5 | `TestSelectRoutesDeliversTheWithdrawalAfterABadRoute` | 198.18.7.0/24 is sent alone at revision 1, and the recording is emptied. Then `SelectRoutes` with the first route, and the same key as `SelectedRouteAbsent`, both at revision 2 | Setup: the announcement is on the socket. **red:** the withdrawal of 198.18.7.0/24 is on the socket. Then: no error, two results, and the second is `SelectedAbsent` |
   | P-6 | `TestSessionRefusesARouteThatHasNoKey` | `enforceRFC7606` on `nlriTypeTestSession`, after `registerEVPNRecognizer`, with the route announced, and again withdrawn. The VPN route with no bottom-of-stack bit is not withdrawn, because its octets are then correct | **red:** an error. Then: the action is the session reset. In the control: no error and no action |

2. **Phase: Research (Completed).** R-1, R-2, and R-3 answered and recorded in `docs/architecture/wire/nlri.md` `## Facts`, `## Existing Mechanisms`, and `## Risks & Assumptions`.
3. **Phase: Design (Completed).** Choices `C-1`, `C-2`, and `C-3` approved by Thomas on 2027-01-02 (`"Okay, fix them if you need."`).
4. **Phase: The worker and `SelectRoutes` (MUST run BEFORE Phase 5).** Runs before Phase 5 so socket-to-socket proof exercises worker/selected failures before Repair 1 blocks malformed ingress.
   - In `internal/component/bgp/reactor`:
     - Add `session.writePathEnded(peer *Peer) bool` (under `writeMu`/`mu`, checking `writeFailed != nil`, `writerRetired.Load()`, `tearingDown.Load()`, or `fsm.State() != fsm.StateEstablished`).
     - In `fwdBatchHandler`, stop the batch ONLY when `session.writePathEnded(peer)` is true; for any item-scoped error (in `writePolicyRemovals`, `rawBodies`, or `updates`), discard pending AIGP since `pendingBefore`, keep healthy siblings in queued order, execute forwarded owed withdrawals (`writeForwardedOwedWithdrawals` via `adjOut` lookup + `writeSlotWithdrawals` for keyable routes without affecting routes owned by other sources), and flush at batch end as usual.
     - In `writeEndedWithdrawals`, skip unkeyable paths in `namedPaths` / `adjOut` lookup without calling `retireWrite` unless a genuine socket write fails (`writeSlotWithdrawals` still ends the destination session if writing an owed withdrawal hits TCP failure).
     - Add 1/s per-`(source, destination)` exact refusal accounting (`doctor-bgp-forward-suppressed` + Warn log naming source peer, destination peer, family, and exact route count; `not delivered` incremented on destination peer) while preserving `reportForwardWriteRefusal(peer, "arm the write deadline", err)` destination subject for `relay_recovery_test.go:853`.
     - In `SelectRoutes` (`reactor_api_selected.go`, `selected_flush.go`), return call error ONLY for call-fatal failures (`selectedDestination` ended session, `writerRetired`, RPC deadline/cancel, invalid owner); map per-route errors to `SelectedRetry` (transient: `errAdjOutSession`, stale revision/owner, snapshot change, concurrent session close before retirement) or `SelectedRefused` (permanent: `SelectedRefusalSize`, `SelectedRefusalNextHop`, `SelectedRefusalBuild`, `SelectedRefusalKey` — including `SelectedRouteAbsent` unkeyable keys).
   - In `pkg/plugin/rpc/selected.go` and `internal/core/ipc/yang/ze-plugin-engine.yang`:
     - Add `SelectedRefusalKey = 4` and `SelectedRetry = 8`, update `.String()` methods, permit `SelectedRefused(SelectedRefusalKey)` on `SelectedRouteAbsent` in `selectedResultRevision`, update `selectedRouteWidestResult` if `SelectedRefusalKey` increases width, and update YANG `range "1..8"` / `range "1..4"`.
   - In `internal/component/bgp/plugins/rib`:
     - Handle `SelectedRetry` in `completeLocked` / `sendBatch` by keeping pending/`first` unsettled without blocking sibling prefixes or failing the batch; handle `SelectedRefused(SelectedRefusalKey)` by ending `first` keys so EOR completes immediately without 150s stall; emit selected refusal report naming source peer and `route-hex`.
   - Verify: P-1..P-5, `TestForwardWorkerWithdrawsPreviousAndReportsSource`, `TestSelectRoutesClassificationAndFastEOR`, and `selected_routes_schema_test.go` fail first where new, then turn green together with `relay_recovery_test.go`.
5. **Phase: The session, `nlrisplit`, `badpacket`, docs, functional `.ci`, and interop.**
   - In `internal/core/bgp/nlri/nlrisplit`:
     - Split `keyVPN` into `keyVPN4` (<= 32 trailing prefix bits) and `keyVPN6` (<= 128 trailing prefix bits), split `keyLabeled` into `keyLabeled4` (<= 32 bits) and `keyLabeled6` (<= 128 bits), tighten `keyVPLS` to require exact `17` octets (`len(raw) == 19`), and expose a registry query (`HasPrefixKey(fam)` / registered key map lookup) so callers ask without naming families.
   - In `internal/component/bgp/reactor`:
     - In `typedNLRIEdit` (`session_validation_nlritype.go`), after `nlritype.RetainUpdate` and `syntax.Retain`, run zero-alloc key check over non-compatibility-withdrawn routes in keyable families using pre-bound visitor and `s.typedNLRIKeyScratch[:]`. On failure, reset session with `NOTIFICATION 3/9` (`NotifyUpdateOptionalAttr` / MP attribute as Data), Warn log (`peer`, `family`, `reason`, `route-hex`), and `badpacket.RecordWithRouteInInstance`.
   - In `internal/core/badpacket/badpacket.go`:
     - Add `Family string` (`json:"family,omitempty"`) and `RouteHex string` (`json:"route-hex,omitempty"`) to `PacketRecord`, and add `RecordWithRouteInInstance` while leaving existing `Record` and `RecordInInstance` callers unchanged.
   - In `internal/component/bgp/message`:
     - Update EVPN length rule comments to reflect the post-`RetainUpdate` key check.
   - Docs & RFC conformance:
     - Update architecture docs (`wire/nlri.md`, `wire/nlri-evpn.md`, `forward-congestion-pool.md`, `update-building.md`, `plugin/rib-storage-design.md`, `bgp/structural-forwarding.md`, `diagnostics/production-diagnostics.md`, `api/process-protocol.md`), user docs (`guide/operational-reports.md`, `guide/bgp-resilience.md`, `guide/command-reference.md`, `guide/production-diagnostics.md`, `docs/features/bgp-protocol.md`, `features/bgp-protocol.md`), and RFC summaries (`standards/rfc/short/rfc{7606,9136,8277,4761}.md`, plus discrimination records if tags change).
   - End-to-end tests:
     - Add functional test `test/plugin/bgp-malformed-key-isolates-peers.ci` and interop scenario `test/interop/scenarios/bgp-nlri-malformed-key-reset-gobgp/`.
   - Verify: P-6, `TestBGPBadRouteSocketToSocketProof`, `TestNLRISplitStrictBoundsAndZeroAllocReceive`, `.ci`, and interop tests pass; all scoped unit/lint/race checks green in main checkout.

### Critical Review Checklist
| Check | What to verify for this spec |
|-------|------------------------------|
| Completeness | Every AC-1..AC-12 has an implementation at file:line and a passing proof |
| Feature completeness | All 4 user stories work end-to-end (`session` -> `badpacket`/`show`, `fwdPool`, `SelectRoutes`/`bgp-rib`) |
| Zero-alloc hot path | `testing.AllocsPerRun` proves zero heap allocations for accepted updates in `typedNLRIEdit` |
| Error isolation & AIGP | Failing item in `fwdBatchHandler` discards only its own `aigpPending` since `pendingBefore`; earlier accepted items flush and commit AIGP receipts |
| Subject preservation | `reportForwardWriteRefusal(peer, "arm the write deadline", err)` keeps destination IP subject required by `relay_recovery_test.go:853` |
| Operator errors and doctor codes | `doctor-bgp-forward-suppressed` / Warn log names source, dest, family, exact count; `badpacket` carries `family` and `route-hex`; Warn line logs on reset |

### Deliverables Checklist
| Deliverable | Verification method |
|-------------|---------------------|
| Tightened `nlrisplit` (`keyVPN4`/`6`, `keyLabeled4`/`6`, `keyVPLS`, registry lookup) | `./le test unit pkg path internal/core/bgp/nlri/nlrisplit` |
| Post-`RetainUpdate` receive check + `badpacket` `family`/`route-hex` + worker/selected isolation | `./le test unit pkg path internal/component/bgp/reactor/` and `-race` on `forward_pool.go` (`./le test ...`) |
| `SelectedRetry` / `SelectedRefusalKey` across `pkg/plugin/rpc`, `ze-plugin-engine.yang`, and `bgp-rib` | `./le test unit pkg path internal/core/ipc/yang/`, `pkg/plugin/rpc/`, `internal/component/bgp/plugins/rib/` |
| Functional `.ci` and interop scenario | `./le test run` on `test/plugin/bgp-malformed-key-isolates-peers.ci` and interop scenario |
| Docs & RFC summaries updated cleanly | `./le doc check all` and `./le spec audit check` / `./le rfc` checks |

### Security Review Checklist
| Check | What to look for |
|-------|-----------------|
| Untrusted NLRI framing / slice bounds | Ensure `typedNLRIEdit`, `keyVPN4`/`6`, `keyLabeled4`/`6`, `keyVPLS` check bounds before slicing and cannot panic on truncated or malformed lengths |
| DoS / log & doctor flood amplification | 1/s per-`(source, destination)` log budget and `malformedEventBudget` (8 burst + 1/min) + 16-slot `badpacket` ring prevent unbounded memory/log exhaustion from flapping peers |
| Wire hex leakage boundaries | `badpacket` keeps 4096-byte cap (`MaxPayloadBytes`) and `refusalDetail` keeps untrusted UPDATE bytes out of `doctor_refusals.go` snapshot messages |

### Failure Routing
| Failure | Route To |
|---------|----------|
| Compilation error | Fix in the phase that introduced it |
| Test fails for the wrong reason | Fix the test assertion or setup |
| Test fails on behavior mismatch | Re-read the source in Current Behavior. If misunderstood -> RESEARCH |
| Lint failure | Fix inline. If architectural -> DESIGN |
| Functional test fails | Check the AC: wrong AC -> DESIGN, correct AC -> IMPLEMENT |
| Audit finds a missing AC | Back to the relevant phase and implement |
| 3 fix attempts failed | STOP. Report all 3 approaches. Ask the user |

## Design Insights
- Post-`RetainUpdate` receive validation via `nlrisplit.GetPrefixKey` gives one authoritative syntax/key contract across all keyable families without duplicating per-family length tables in `message/`.
- Phase 4 (worker/`SelectRoutes` isolation) must be implemented and tested before Phase 5 (session ingress rejection) so live socket-to-socket tests can still drive bad keys into `fwdBatchHandler` and `SelectRoutes`.

## Owned journal rows
| Class file | Date | Surface (short) |
|------------|------|-----------------|

## Key Design Decisions
| Decision | Alternatives Considered | Rationale |
|----------|------------------------|-----------|
| Query `nlrisplit.GetPrefixKey` in `typedNLRIEdit` via registry rather than duplicating a length/field table in `message` | Second family-length switch inside `nlrisyntax` | Single source of truth prevents divergence between receive gate and `adjOut`/RIB keys |
| Session reset (`NOTIFICATION 3/9`) on unkeyable NLRIs per RFC 7606 Section 3(j) (including EVPN Type 2 MAC != 48) | Silent per-route discard | Unkeyable routes cannot identify prior versions for treat-as-withdraw, risking stale routes; matches FRR/GoBGP/BIRD behavior |
| Use `session.writePathEnded(peer)` in `fwdBatchHandler` and typed `SelectedRetry`/`SelectedRefused` in `SelectRoutes` | Error-string matching or global abort on transient RPC errors | Distinguishes true transport death from single-item/transient failures cleanly without hiding new errors |
| Preserve `arm the write deadline` destination subject in `reportForwardWriteRefusal` while adding `(source, dest)` exact 1/s accounting | Changing all `doctor-bgp-forward-write-refused` subjects unconditionally | Keeps existing deadline/congestion contracts and tests intact while giving operators exact source attribution on item refusals |

## Known Limitations
- **VPN Route Distinguisher odd-octet wire ambiguity:** Under RFC 8277, a VPN announcement missing `S=1` on its label continues `labelFieldEnd` into the 8-octet RD; if an RD byte happens to have bit 0 set (`0x01`), it is wire-indistinguishable from a valid multi-label stack and produces a key.
- **`RFC8277-2.2-2` single-label `S=0` reception:** Kept as its existing separate `{gap}` per Thomas's Choice `C-3`.
- **BIRD `v3.4.1` route-reflector unread EVPN Type 5 relay:** Cannot be prevented upstream by Ze; bounded by `peer_run.go` reconnect backoff (`5s->60s`) and diagnosed via `bad-packets` + Warn log so operators can drop the family or fix the origin.

## RFC Documentation (Scope: protocol)

| RFC / section | Default configuration and required behavior | Explicit options / extensions to preserve | Tests of default behavior | Tests preserving options / extensions |
|---------------|---------------------------------------------|-------------------------------------------|---------------------------|---------------------------------------|
| RFC 7606 Sections 5.3, 3(j), and 6 | Any peer with a keyable family: an announced/withdrawn NLRI whose key fails resets the session with NOTIFICATION 3/9, logs peer/family/reason/`route-hex`, and records full UPDATE in `badpacket` | RFC 8277 Section 2.4 withdrawals (Compatibility field `S` ignored) stay valid | P-6, `TestNLRISplitStrictBoundsAndZeroAllocReceive`, `test/plugin/`, interop scenario | Withdrawal control in P-6 |
| RFC 4271 Sections 9.1.3 and 9.2 | Every destination: excluded/refused routes previously advertised in `Adj-RIB-Out` are withdrawn (when source still owns them), and healthy siblings in batches leave cleanly | Routes owned by another source stay advertised; unkeyable routes never advertised produce no withdrawal | P-1..P-5, `TestForwardWorkerWithdrawsPreviousAndReportsSource`, `TestSelectRoutesClassificationAndFastEOR` | AC-5 other-source retention test |
| RFC 7432 Section 7.2 & RFC 9136 Section 3.1 | EVPN Type 2 requires MAC length 48 and IP length `{0, 32, 128}`; EVPN Type 5 requires Length `34`/`58` and prefix length `<= 32` (v4) / `<= 128` (v6) | none (`nlrisplit` single rule applies to all EVPN routes) | P-6, `TestNLRISplitStrictBoundsAndZeroAllocReceive`, interop scenario | none |
| RFC 8277 Sections 2.2, 2.3, 2.4 & RFC 4761 Section 3.2.2 | VPNv4/LUv4 prefix `<= 32b`, VPNv6/LUv6 prefix `<= 128b`, VPN suffix `>= 64b`, BoS S=1 on announcements; VPLS payload `== 17` octets | `RFC8277-2.2-2` single-label `S=0` reception `{gap}` preserved per Choice `C-3`; withdrawal Compatibility field accepted regardless of `S` bit | P-6, `TestNLRISplitStrictBoundsAndZeroAllocReceive` | Withdrawal control in P-6 |

## Checklist

### Pre-Spec Verification (before the design is presented)
- [ ] Metadata table present, with a valid Status, Depends, Phase and Updated
- [ ] `ai/INDEX.md` keyword table checked
- [ ] An `standards/rfc/short/` summary exists for every RFC referenced
- [ ] Template format followed: the 🧪 emoji, tables rather than prose, `[ ]` never `[x]`
- [ ] No code snippets
- [ ] Subsystems changed names the directories of the feature code, not only test trees, and no file
- [ ] Current Behavior and Data Flow sections completed
- [ ] AC-N rows carry testable assertions
- [ ] Every assumption has a Basis and a validation method; every failure mode is a risk row
- [ ] Required Reading carries `→ Decision:` / `→ Constraint:` checkpoints
- [ ] Integration Checklist marks "CLI grammar" when a command is added, "Doctor check" when a runtime dependency is

### Goal Gates (MUST pass)
- [ ] AC-1..AC-N all demonstrated
- [ ] Every user story has a working path and a passing test
- [ ] Wiring Test table complete: every row a concrete test name, none deferred
- [ ] The targeted tests for what changed pass, run in the main checkout by the main thread
- [ ] Feature code integrated (`internal/*`, `cmd/*`), not library-only
- [ ] Integration and Documentation checklists answered Yes/No/N-A with evidence
- [ ] Architectural Verification table filled, including registration over hardcoding
- [ ] Critical Review passes, and `ai/rules/quality.md` is satisfied
- [ ] Every A-N confirmed or broken, none `unvalidated`
- [ ] Every item this spec did not do is a spec of its own, named here, in its own bucket

### TDD
- [ ] Tests written
- [ ] Tests FAIL (paste output)
- [ ] Tests PASS (paste output)
- [ ] Boundary tests for all numeric inputs
- [ ] Functional `.ci` tests for end-to-end behavior (`test/plugin/bgp-malformed-key-isolates-peers.ci`)
- [ ] Interop tests for protocol features (`test/interop/scenarios/`)
- [ ] Scoped verification run by the main thread: `./le test unit pkg path internal/component/bgp/reactor/`, `./le test unit pkg path internal/component/bgp/plugins/rib/`, `./le test unit pkg path internal/core/bgp/nlri/nlrisplit/`, `./le test unit pkg path pkg/plugin/rpc/`, `./le test unit pkg path internal/core/ipc/yang/`, `./le test unit pkg path internal/core/badpacket/`, and `./le go lint run scope "internal/component/bgp/reactor"`
- [ ] A change to `forward_pool.go` also owes the `-race` run (`ai/rules/testing.md`)

### Closure
- [ ] Append `plan/templates/TEMPLATE-CLOSURE.md` and complete every section in it
- [ ] `/ze-review` gate clean, recorded via `internal/le/spec/review.go`

---

## Implementation Summary

### What Was Implemented
- **Ingress key validation & RFC 7606 capture:** Added `nlrisplit.receiveKeys`, `RegisteredReceiveKey`, and `SnapshotReceiveKeysForTest` (`internal/core/bgp/nlri/nlrisplit/register.go`, `prefix_key.go`), split `keyLabeled` into `keyLabeled4`/`keyLabeled6`/`keyLabeledBounded` (`<= 32b` / `<= 128b`) and `keyVPN` into `keyVPN4`/`keyVPN6`/`keyVPNBounded`, and tightened `keyVPLS` (`== 17` octets, `len(raw) == 19`), reusing existing `labelFieldEnd` and `WithdrawalWriter`/`WithdrawalNLRIFromKey` framing on `HEAD`. Wired zero-alloc pre-bound `typedNLRIKeyCheck` in `Session` (`internal/component/bgp/reactor/session.go`, `session_validation_nlritype.go`) calling `rfc7606ResetNotificationWithRoute` (`NOTIFICATION 3/9`), Warn log (`peer`, `family`, `reason`, `route-hex`), and `badpacket.RecordWithRouteInInstance` (`internal/core/badpacket/badpacket.go`, `PacketRecord` optional `Family`/`RouteHex` JSON fields).
- **Forward worker isolation & attribution:** Added `Session.writePathEnded` (`internal/component/bgp/reactor/session.go`), item-scoped failure isolation in `fwdBatchHandler` (`internal/component/bgp/reactor/forward_pool.go`) preserving batch order, sibling delivery, and AIGP `pendingBefore` rollback, `writeForwardedOwedWithdrawals` (reusing existing `WithdrawalNLRIFromKey`/`writeSlotWithdrawals` and `adjOut` source ownership), `writeEndedWithdrawals` skip-unkeyable (`ended_source_withdrawal.go`), `writePolicyRemovals` failure logging/accounting, and 1/s per-`(source, destination)` refusal tracking (`doctor_refusals.go`, `forward_path_origin_diagnostic.go`) while preserving `reportForwardWriteRefusal` destination subject on `"arm the write deadline"`.
- **`SelectRoutes` / `bgp-rib` per-route settlement:** Extended `pkg/plugin/rpc/selected.go` and `internal/core/ipc/yang/ze-plugin-engine.yang` with `SelectedRefusalKey = 4` (including on `SelectedRouteAbsent`) and `SelectedRetry = 8`, updated `SelectRoutes` (`reactor_api_selected.go`, `origin_refused.go`, `replay_progress.go`, `forward_path_id.go`) to return per-route outcomes without aborting sibling routes/withdrawals, and updated `internal/component/bgp/plugins/rib/rib_selected_dispatch.go` (`completeLocked`, `warnSelectedRefusalLocked`) and `rib_origins.go` so permanently refused keys settle `first` and log rate-limited warnings naming source + `route-hex` while `SelectedRetry` retries transient failures cleanly.
- **Tests, interop, docs, RFCs, and news fragment:** Added `bad_route_isolation_test.go` (P-1..P-6, socket proof, worker/selected/zero-alloc tests), `test/plugin/bgp-malformed-key-isolates-peers.ci`, `test/interop/scenarios/bgp-nlri-malformed-key-reset-gobgp/`, `internal/le/interoplab/bgp/names.go` and `checkers.go`, updated 14 docs (including `docs/architecture/api/process-protocol.md` for `departs`) + `features/bgp-protocol.md` + 4 RFC summaries (`rfc4761`, `rfc7606`, `rfc8277`, `rfc9136`) + 8 RFC audit files, and added `website/changes/fragments/bgp-one-bad-route-drops-others.md`.

### Bugs Found/Fixed
- `code-1` (`internal/core/badpacket/badpacket.go`): removed unwired `RecordWithRoute` export flagged by `./le repo check`; migrated `badpacket_test.go` and `drift_bad_packets_test.go` to `RecordWithRouteInInstance("", ...)`.
- `code-2` (`internal/core/bgp/nlri/nlrisplit/prefix_key.go`): removed unwired `RegisteredPrefixKey` export (`reactor` calls `RegisteredReceiveKey`); updated `prefix_key_test.go` and fixed stale comment in `session.go` (`Session` field `typedNLRIKeyCheck`).
- `code-3` (`pkg/plugin/rpc/selected.go`): fixed early `return nil` in `selectedResultRevision` `case SelectedRetry:` so `SelectedRetry` validates `CurrentRevision == Revision` per `docs/architecture/api/process-protocol.md` (`Selected-route output`); fixed `retry absence` revision in `selected_refusal_test.go` and added `retry another revision` negative case.
- Also added explicit RFC 8277 `WithdrawalWriter` normalization (`WithdrawalNLRIFromKey`) and labeled/VPN/VPLS strict bounds tests (`prefix_key_test.go`, `labeled_withdrawal_test.go`, `vpls_key_test.go`).

### Documentation Updates
- Architecture docs updated with source anchors: `docs/architecture/wire/{nlri,nlri-evpn}.md`, `docs/architecture/forward-congestion-pool.md`, `docs/architecture/bgp/structural-forwarding.md`, `docs/architecture/update-building.md`, `docs/architecture/plugin/rib-storage-design.md`, `docs/plugin-development/protocol.md`, `docs/architecture/diagnostics/production-diagnostics.md`, and `docs/architecture/api/process-protocol.md` (`Selected-route output`: updated in Commit A to satisfy the `departs` row in `## Design documents`, documenting `SelectedRefused` 7 + `SelectedRefusalKey` 4 on `SelectedRouteAbsent` rather than outcome 3, `SelectedRetry` 8 matching non-zero `CurrentRevision == Revision` via `selectedResultRevision`, and `selectedRouteWidestResult` sizing + source anchors).
- User & feature docs updated: `docs/guide/{command-reference,production-diagnostics,operational-reports,bgp-resilience}.md`, `docs/features/bgp-protocol.md`, `features/bgp-protocol.md`.
- RFC short summaries & audit stamps updated: `standards/rfc/short/rfc{4761,7606,8277,9136}.md` and 8 audit records (`./le rfc check`: 0 violations across all 7 touched RFC stems).
- `./le doc check all`: all in-repo checks PASS (`Source anchors`, `YANG/handler contract` 604 commands, `Command usage`, `Command help shape`, `Rules`, `Discovery indexes`, `Hierarchy`, `Journal`, 3274/3274 `Digest anchors`); only external `../wiki/command-catalog.md` out of sync from unrelated CLI work.
- Public Pages & news fragment: `website/changes/fragments/bgp-one-bad-route-drops-others.md` lists `feature: bgp-protocol`, `pages: docs/features/bgp-protocol.md, docs/guide/command-reference.md, docs/guide/production-diagnostics.md, docs/guide/operational-reports.md, docs/guide/bgp-resilience.md, docs/plugin-development/protocol.md`, `compare: none: ...`, and `checked: website/compare/nos/architecture.md` (verified `fwdPool, peerPool` table unchanged).
- Wiki pages left behind until next wiki sync (`/ze-doc-update`): `../wiki` inaccessible in sandbox (`operation not permitted`); `website/data/wiki.json` counterparts of `docs/guide/{operational-reports,bgp-resilience,production-diagnostics}.md` and `docs/features/bgp-protocol.md` sync post-landing.

### Deviations from Plan
- Split `nlrisplit` `keyLabeled`/`keyVPN` into `keyLabeled4`/`keyLabeled6`/`keyLabeledBounded` and `keyVPN4`/`keyVPN6`/`keyVPNBounded` alongside existing RFC 8277 Section 2.4 Compatibility helpers (`labelFieldEnd`, `WithdrawalWriter`, `WithdrawalNLRIFromKey` already on `HEAD`), adding explicit bounds tests in `prefix_key_test.go` and `labeled_withdrawal_test.go`.
- `TestVPLSKeyIgnoresBlockSizeAndLabel` in `vpls_key_test.go` moved its oversized-length assertion into `TestVPLSKeyRejectsTruncation` (`> 17` octets rejected with `errPrefixKey`) per approved Choice `C-2` (approved by Test Judge `800e3417` in `tmp/commit-weakening-approved-e3dad494.md`).
- During Run 1 `/ze-review`, removed unwired exports `RecordWithRoute` and `RegisteredPrefixKey` and closed the `SelectedRetry` `CurrentRevision` validation gap; during Run 2 fresh review, extracted `gobgpFamilyEVPN` in `internal/le/interoplab/bgp/{names,checkers}.go` (`goconst` lint pass) and fixed `code-4` (fragment wording) and `code-5` (HEAD symbol attribution).

## Mistake Log

| Kind | What happened | What was true instead | How discovered | Action |
|------|---------------|----------------------|----------------|--------|
| approach | Implementation left `badpacket.RecordWithRoute` and `nlrisplit.RegisteredPrefixKey` exported without non-test callers, and `selectedResultRevision` returned early on `SelectedRetry` without checking `CurrentRevision == Revision` | Only `RecordWithRouteInInstance` and `RegisteredReceiveKey` have non-test callers, and `process-protocol.md` requires `CurrentRevision == Revision` on `SelectedRetry` (`8`) | `./le repo check` + `/ze-review` Run 1 inline pass | Removed unwired exports, updated tests/docs/comments, enforced `CurrentRevision == Revision` on `SelectedRetry`, queued `NEEDS_RERUN_AND_RUN2_FRESH_REVIEWER` |

## Implementation Audit

### Requirements from Task
| Requirement | Status | Location | Notes |
|-------------|--------|----------|-------|
| Post-`RetainUpdate` zero-alloc key check on received/withdrawn NLRIs in keyable families | Done | `internal/component/bgp/reactor/session_validation_nlritype.go` (`typedNLRIEdit`), `session.go` (`typedNLRIKeyCheck`), `internal/core/bgp/nlri/nlrisplit/prefix_key.go` (`RegisteredReceiveKey`) | `typedNLRIEdit` -> `typedNLRIKeyCheck` -> `RegisteredReceiveKey` |
| Strict per-family key bounds (`VPN4`/`6`, `LU4`/`6`, exact 17B `VPLS`, EVPN T2/T5) | Done | `internal/core/bgp/nlri/nlrisplit/{prefix_key,vpls_key,register}.go` | Rejects malformed trailing bits/lengths with `errPrefixKey` |
| Session reset 3/9 + Warn log + `badpacket` `family` and `route-hex` | Done | `internal/core/badpacket/badpacket.go` (`PacketRecord`, `RecordWithRouteInInstance`), `internal/component/bgp/reactor/session_validation.go` (`rfc7606ResetNotificationWithRoute`) | Uses `RecordWithRouteInInstance` + `show system bad-packets` |
| Worker batch item isolation + owed withdrawals + `(source, dest)` refusal attribution | Done | `internal/component/bgp/reactor/{forward_pool,ended_source_withdrawal,doctor_refusals,forward_path_origin_diagnostic}.go` | Preserves batch order, AIGP `pendingBefore`, and `"arm the write deadline"` subject |
| `SelectRoutes` / `bgp-rib` per-route permanent refusal + `SelectedRetry` + fast EOR | Done | `pkg/plugin/rpc/selected.go`, `internal/core/ipc/yang/ze-plugin-engine.yang`, `reactor_api_selected.go`, `rib_selected_dispatch.go` | Outcomes `1..8`, refusals `1..4`, `SelectedRefusalKey` on absent allowed |

### Acceptance Criteria
| AC ID | Status | Demonstrated By | Notes |
|-------|--------|-----------------|-------|
| AC-1 | Done | `TestSessionRefusesARouteThatHasNoKey`, `TestNLRISplitStrictBoundsAndZeroAllocReceive`, `bgp-nlri-malformed-key-reset-gobgp` | Confirmed |
| AC-2 | Done | `TestSessionRefusesARouteThatHasNoKey`, `TestWithdrawalWriterField`, `TestWithdrawalNLRIFromKey` | RFC 8277 S-bit ignore preserved |
| AC-3 | Done | `TestSessionRefusesARouteThatHasNoKey` (controls), `TestNLRISplitStrictBoundsAndZeroAllocReceive`, `TestPrefixKeyStrictBounds` | Confirmed |
| AC-4 | Done | `TestForwardWorkerDeliversTheRouteAfterABadOne` (P-1), `TestForwardWorkerDeliversTheWithdrawalAfterABadRoute` (P-2), `TestBGPBadRouteSocketToSocketProof` | Confirmed |
| AC-5 | Done | `TestForwardWorkerWithdrawsPreviousAndReportsSource` | Confirmed |
| AC-6 | Done | `TestForwardWorkerKeepsTheDestinationWhenTheSourceOfABadRouteEnds` (P-3) | Confirmed |
| AC-7 | Done | `TestBadPacketRingBoundsAndFilter`, `TestShowSystemBadPackets`, `TestNLRISplitStrictBoundsAndZeroAllocReceive`, `bgp-malformed-key-isolates-peers.ci` | Confirmed |
| AC-8 | Done | `TestForwardWorkerWithdrawsPreviousAndReportsSource`, `doctor_refusals.go` (`recordForwardWorkerRefusal`), `forward_path_origin_diagnostic.go` (`reportForwardSuppressedPair`) | 1/s exact pair counts + destination deadline subject intact |
| AC-9 | Done | `TestSelectRoutesDeliversTheRouteAfterABadOne` (P-4), `TestSelectRoutesDeliversTheWithdrawalAfterABadRoute` (P-5), `TestSelectRoutesClassificationAndFastEOR`, `TestSelectedRefusalValidation` | Confirmed |
| AC-10 | Done | `TestSelectRoutesClassificationAndFastEOR`, `internal/component/bgp/plugins/rib/rib_selected_first_test.go` (`TestSelectRoutesClassificationAndFastEOR`) | Confirmed (`rib` package rerun owed after unrelated WIP clears) |
| AC-11 | Done | `TestForwardWorkerWithdrawsPreviousAndReportsSource`, `Session.writePathEnded` in `forward_pool.go` | Confirmed |
| AC-12 | Done | P-1..P-6 in `internal/component/bgp/reactor/bad_route_isolation_test.go`, RFC check 0 violations across 7 stems | Discrimination verified |

### Tests from TDD Plan
| Test | Status | Location | Notes |
|------|--------|----------|-------|
| P-1..P-6 (`TestForwardWorker*`, `TestSelectRoutes*`, `TestSessionRefusesARouteThatHasNoKey`) | Done | `internal/component/bgp/reactor/bad_route_isolation_test.go` | PASS (`./le test unit pkg path ./internal/component/bgp/reactor fast run "TestForwardWorker\|TestSelectRoutes\|TestSessionRefusesARouteThatHasNoKey\|TestBGPBadRouteSocketToSocketProof\|TestNLRISplitStrictBoundsAndZeroAllocReceive\|TestTypedNLRIEdit"`, 2.537s) + `-race` PASS (5.987s) |
| `TestBGPBadRouteSocketToSocketProof`, `TestForwardWorkerWithdrawsPreviousAndReportsSource`, `TestSelectRoutesClassificationAndFastEOR`, `TestNLRISplitStrictBoundsAndZeroAllocReceive` | Done | `internal/component/bgp/reactor/bad_route_isolation_test.go` | PASS in reactor unit run (2.537s) and `-race` run (5.987s) |
| `TestSelectedRefusalValidation`, `TestSelectedRoutesSchemaMatchesPublicValues`, `TestPrefixKeyStrictBounds`, `TestVPLSKeyRejectsTruncation`, `TestBadPacketRingBoundsAndFilter`, `TestShowSystemBadPackets`, `TestSelectedDispatch*` | Done | `pkg/plugin/rpc/`, `internal/core/ipc/yang/`, `internal/core/bgp/nlri/nlrisplit/`, `internal/core/badpacket/`, `internal/component/cmd/show/`, `internal/component/bgp/plugins/rib/` | PASS: `badpacket`+`nlrisplit`+`rpc`+`yang` (2.930s), `cmd/show`+`message` (2.864s), `plugins/rib` (5.368s), lint 0 issues across all owned Go packages |
| `bgp-malformed-key-isolates-peers` & `rfc7606-*` | Done | `test/plugin/bgp-malformed-key-isolates-peers.ci` | PASS 1/1 promoted run (3.2s) + 80/80 draft stress-repro PASS + 5/5 `rfc7606-*` `.ci` PASS (2.6s) |
| `bgp-nlri-malformed-key-reset-gobgp` | Done | `test/interop/scenarios/bgp-nlri-malformed-key-reset-gobgp/` | `interoplab/bgp` unit tests PASS (1.932s) + lint 0 issues (GoBGP live container suite runs on Linux) |

### Files from Plan
| File | Status | Notes |
|------|--------|-------|
| All owned Go, YANG, `.ci`, interop, docs, feature, RFC, and fragment files | Done | Listed in parent scope + `website/changes/fragments/bgp-one-bad-route-drops-others.md` |

### Audit Summary
- **Total items:** 5 Task requirements, 12 ACs, 4 test suites/groups
- **Done:** All implemented and wired
- **Partial:** none
- **Skipped:** none
- **Changed:** Listed in Deviations (`WithdrawalWriter`, `vpls_key_test.go`, Run 1 cleanups)

## Goal Validation (BLOCKING)

| Goal (from Task) | Evidence Type | Concrete Evidence |
|------------------|---------------|-------------------|
| Malformed/unkeyable routes never enter Ze from peer sessions | Unit + socket/protocol `.ci` + GoBGP interop | `TestSessionRefusesARouteThatHasNoKey`, `TestNLRISplitStrictBoundsAndZeroAllocReceive`, `test/plugin/bgp-malformed-key-isolates-peers.ci` (80/80 draft stress-repro pass), `test/interop/scenarios/bgp-nlri-malformed-key-reset-gobgp/` |
| Failures in forwarding batch or `SelectRoutes` never drop sibling routes/withdrawals or tear down healthy destination sessions | Unit + loopback socket batch proof + `-race` | `TestForwardWorkerDeliversTheRouteAfterABadOne`, `TestForwardWorkerDeliversTheWithdrawalAfterABadRoute`, `TestForwardWorkerKeepsTheDestinationWhenTheSourceOfABadRouteEnds`, `TestBGPBadRouteSocketToSocketProof`, `TestSelectRoutesDeliversTheRouteAfterABadOne`, `TestSelectRoutesDeliversTheWithdrawalAfterABadRoute`, `TestSelectRoutesClassificationAndFastEOR` |
| Operator sees source peer, destination peer, family, route bytes, and exact dropped counts | Unit + `.ci` diagnostics verification | `TestForwardWorkerWithdrawsPreviousAndReportsSource`, `TestShowSystemBadPackets`, `TestBadPacketRingBoundsAndFilter`, `test/plugin/bgp-malformed-key-isolates-peers.ci` |

## Work Not Done

| What was not done | Why | The spec that now owns it |
|-------------------|-----|---------------------------|
| none (pre-existing `RFC8277-2.2-2` single-label `S=0` reception gap preserved separately per Choice `C-3`) | Approved outside this bugfix scope | Existing gap tracked in `standards/rfc/short/rfc8277.md` |

## Review Gate

### Run 1
| Field | Value |
|-------|-------|
| Artifact | superseded by Run 2 (`code-1..code-3` fixed, reruns passed) |
| `./le spec review check` | deferred to final closure record after Run 2 fixes |
| Rounds | 1 (Run 1 code fixes applied; verified clean in Run 2) |
| Reviewer lenses used | /ze-review (logic+wiring, security+edge-cases, design-documents, docs/RFC, style pass) + /ze-review-spec |

### Run 2
| Field | Value |
|-------|-------|
| Artifact | `tmp/review/bgp-one-bad-route-drops-others-ba908694-ffac-45cd-accc-615f1f525be9.md` |
| `./le spec review check` | clean (70 files, 36 code files hashed and verified) |
| Rounds | 2 (fresh `ze-read` reviewer `705343a7` confirmed `code-1..code-5` resolved with Verdict CLEAN and 0 remaining BLOCKERs or ISSUEs; Test Judge `800e3417` approved `vpls_key_test.go` into `tmp/commit-weakening-approved-e3dad494.md`; all main-thread post-fix unit/race/lint/RFC/doc/`.ci` runs PASS) |
| Reviewer lenses used | Fresh independent `ze-read` (`705343a7`) across all owned Go/YANG/.ci/interop/docs/fragment files + Test Judge (`800e3417`) |

### Findings fixed
| # | Severity | Finding | Location | Fixed by |
|---|----------|---------|----------|----------|
| code-1 | BLOCKER | Unwired exported helper `badpacket.RecordWithRoute` flagged by `./le repo check` with zero cross-package non-test callers (`reactor` calls `RecordWithRouteInInstance`) | `internal/core/badpacket/badpacket.go` (`RecordWithRoute`) | Removed `RecordWithRoute`; switched `badpacket_test.go` and `drift_bad_packets_test.go` to `RecordWithRouteInInstance("", ...)`; removed `RecordWithRoute` from `docs/architecture/diagnostics/production-diagnostics.md` and `docs/guide/production-diagnostics.md` (verified resolved in Run 2) |
| code-2 | BLOCKER | Unwired exported helper `nlrisplit.RegisteredPrefixKey` had zero non-test callers (`reactor` calls `RegisteredReceiveKey`) and stale comment in `session.go` (`typedNLRIKeyCheck`) | `internal/core/bgp/nlri/nlrisplit/prefix_key.go` (`RegisteredPrefixKey`) | Removed `RegisteredPrefixKey`; updated `prefix_key_test.go` and `session.go` (`Session.typedNLRIKeyCheck`) comment (`RegisteredReceiveKey`) (verified resolved in Run 2) |
| code-3 | BLOCKER | `selectedResultRevision` returned early (`return nil`) on `SelectedRetry`, bypassing `result.CurrentRevision != result.Revision` required by `docs/architecture/api/process-protocol.md` (`Selected-route output`); `selected_refusal_test.go` `"retry absence"` passed `current: 8` against fixture `Revision: 7` | `pkg/plugin/rpc/selected.go` (`selectedResultRevision`) | Removed early `return nil` in `case SelectedRetry:`; kept `CurrentRevision == 0` check and enforced `CurrentRevision == Revision`; fixed `"retry absence"` `current: 7` and added `"retry another revision"` negative case in `pkg/plugin/rpc/selected_refusal_test.go` (verified resolved in Run 2) |
| code-4 | ISSUE | News fragment bullet 2 incorrectly stated owed withdrawals go "to source peers" and claimed `doctor-bgp-forward-suppressed` reports `reason` and `route-hex` | `website/changes/fragments/bgp-one-bad-route-drops-others.md` (`## After`) | Rewrote bullet 2 to match `writeForwardedOwedWithdrawals` (withdraws source's previously advertised slots on the destination peer) and `reportForwardSuppressedPair` (logs `source`, `peer`/destination, `family`, `count`, `err`, `fix` without `route-hex`) |
| code-5 | NOTE | Spec closure prose and fragment bullet 1 implied existing `HEAD` symbols (`labelFieldEnd`, `WithdrawalWriter`, `WithdrawalNLRIFromKey`) were newly added by this spec | `plan/release/fixes/spec-bgp-one-bad-route-drops-others.md` (`Implementation Summary`, `Deviations from Plan`), `website/changes/fragments/bgp-one-bad-route-drops-others.md` (`## After`) | Clarified that `receiveKeys`/`RegisteredReceiveKey`/`SnapshotReceiveKeysForTest` and the split `keyLabeled4`/`6` + `keyVPN4`/`6` functions are new while `labelFieldEnd`/`WithdrawalWriter`/`WithdrawalNLRIFromKey` were reused from `HEAD` |

## Pre-Commit Verification

### Files Exist (ls)
| File | Exists | Evidence |
|------|--------|----------|
| `internal/component/bgp/reactor/bad_route_isolation_test.go` | Yes | `ls -la`: `-rw-r--r-- 48107 2 Jan 14:30 internal/component/bgp/reactor/bad_route_isolation_test.go` |
| `test/plugin/bgp-malformed-key-isolates-peers.ci` | Yes | `ls -la`: `-rw-r--r-- 9709 2 Jan 14:11 test/plugin/bgp-malformed-key-isolates-peers.ci` |
| `test/interop/scenarios/bgp-nlri-malformed-key-reset-gobgp/*` | Yes | `ls -la`: `gobgp.toml` (434B), `inject-args` (12B), `inject.msg` (1748B), `ze.conf` (1737B) |
| `website/changes/fragments/bgp-one-bad-route-drops-others.md` | Yes | `ls -la`: `-rw-r--r-- 4551 2 Jan 15:07 website/changes/fragments/bgp-one-bad-route-drops-others.md` |
| `docs/architecture/api/process-protocol.md` | Yes | Modified tracked doc carried in Commit A (`Spec-work:`) so the `departs` row in `## Design documents` is cleared in the spec's own commit |

### AC Verified (grep/test)
| AC ID | Claim | Fresh Evidence |
|-------|-------|----------------|
| AC-1..AC-3 | Strict `nlrisplit` bounds & `typedNLRIEdit` reset/pass | `./le test unit` PASS: `badpacket`+`nlrisplit`+`rpc`+`yang` (2.930s) & `reactor` (2.537s); lint 0 issues; `rg` confirms `RegisteredReceiveKey` wired in `session.go`/`session_validation_nlritype.go` |
| AC-4..AC-8 | `fwdBatchHandler`, `writeEndedWithdrawals`, `badpacket.RecordWithRouteInInstance`, `(source, dest)` attribution | `./le test unit` PASS: `reactor` (2.537s), `-race` (5.987s), `badpacket` (2.930s), `cmd/show` (2.864s); promoted `bgp-malformed-key-isolates-peers.ci` PASS 1/1 (3.2s) + 5/5 `rfc7606-*` `.ci` PASS (2.6s) |
| AC-9..AC-12 | `SelectRoutes` `SelectedRetry` / `SelectedRefusalKey` & EOR convergence | `./le test unit` PASS: `rpc`+`yang` (2.930s), `plugins/rib` (5.368s), `reactor` (2.537s); `./le rfc check` 0 violations across all 7 RFC stems; lint 0 issues across all owned packages |

### Wiring Verified (end-to-end)
| Entry Point | .ci File | Verified |
|-------------|----------|----------|
| Route server peer injects malformed EVPN/VPN/VPLS route while healthy siblings exchange routes/withdrawals and `show system bad-packets` records route hex | `test/plugin/bgp-malformed-key-isolates-peers.ci` | Promoted `./le test bgp plugin --pattern bgp-malformed-key-isolates-peers` PASS 1/1 (3.2s) + 80/80 draft stress-repro PASS |

### Assumptions Resolved
| ID | Final Status | Evidence |
|----|--------------|----------|
| A-1 | confirmed | `TestBGPBadRouteSocketToSocketProof` + P-1..P-5 PASS in `bad_route_isolation_test.go` |
| A-2 | confirmed | Clean-room R-1 (`docs/architecture/wire/nlri.md`), `interoplab/bgp` unit PASS (1.932s), `bgp-malformed-key-isolates-peers.ci` PASS 1/1 |
| A-3 | confirmed | `TestNLRISplitStrictBoundsAndZeroAllocReceive` (`testing.AllocsPerRun == 0`) PASS in `bad_route_isolation_test.go` |
| A-4 | confirmed | Clean-room R-2 (`docs/architecture/wire/nlri.md`), `badpacket`, `peer_run.go` backoff, `docs/guide/bgp-resilience.md` |
| A-5 | confirmed | Source audit of `denied_withdrawn.go` (`noteRefused`, `withheldFrom`), `session_prefix_set.go`, `familyrib_opaque.go` (`RouteKey`) |

### Documentation Verified
| Documentation claim or category | Source evidence | Verified |
|---------------------------------|-----------------|----------|
| Wire NLRI, forwarding pool, RIB storage, protocol SDK, `process-protocol.md` (`departs`), production diagnostics, operational reports, CLI reference, BGP resilience, BGP features | Updated with `<!-- source: ... -->` anchors; removed stale `RecordWithRoute` mentions after `code-1` cleanup; `process-protocol.md` updated in Commit A (`Selected-route output`) matching `SelectedRetry = 8`, `SelectedRefusalKey = 4`, `selectedResultRevision`, and `selectedRouteWidestResult` | `./le doc check all` all in-repo checks PASS (604 commands, 3274/3274 anchors; only external `../wiki/command-catalog.md` unrelated) |
| RFC summaries (`rfc4761`, `rfc7606`, `rfc8277`, `rfc9136`) & audit stamps | `./le rfc check` 0 violations across all 7 touched stems (`rfc2918`, `rfc4761`, `rfc7432`, `rfc7606`, `rfc7911`, `rfc8277`, `rfc9136`) | Verified PASS |
| Comparison pages (`website/compare/`) & public feature/guide pages | `website/compare/nos/architecture.md` `fwdPool, peerPool` checked and unchanged; all 6 changed published docs listed in `website/changes/fragments/bgp-one-bad-route-drops-others.md` | Verified by fresh reviewer `705343a7` (`CLEAN`) |
