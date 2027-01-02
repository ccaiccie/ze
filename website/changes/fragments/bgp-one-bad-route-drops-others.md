---
spec: bgp-one-bad-route-drops-others
topic: BGP
feature: bgp-protocol
pages: docs/features/bgp-protocol.md, docs/guide/command-reference.md, docs/guide/production-diagnostics.md, docs/guide/operational-reports.md, docs/guide/bgp-resilience.md, docs/plugin-development/protocol.md
compare: none: checked website/compare/nos/architecture.md (forwarding pools table still matches); no comparison page discusses malformed BGP route-key isolation
checked: website/compare/nos/architecture.md
found-by: review
---

## Before

A BGP peer negotiating EVPN, labeled-unicast, L3VPN, or VPLS could send an UPDATE whose outer NLRI length matched the frame while inner route-key fields were malformed (for example, an EVPN route prefix length above 32 bits for IPv4 or 128 bits for IPv6, a truncated VPLS body, or a labeled/VPN suffix exceeding the address family). Ze accepted the UPDATE at ingress and deferred route-key extraction to outbound forwarding and `bgp-rib` selection dispatch:

- Inside a destination's forwarding batch, one unkeyable or failing route aborted the remainder of the 1024-item batch, dropping unrelated peers' routes and withdrawals without notifying the affected source peers.
- If a source peer went down while an unkeyable route remained in its pending withdrawals, attempting to emit the withdrawal dropped the unrelated destination peer's BGP session.
- Inside `bgp-rib` selected-route dispatch (`select-routes` / `select-refresh`), one failing route failed the entire batch with an uncertain error, leaving sibling routes unadvertised behind repeated 1-second retries until End-of-RIB stalled.
- Session logs and doctor reports named the victim destination peer rather than the source peer that sent the malformed route, and `show system bad-packets` did not identify the offending address family or route bytes.

## After

Malformed route keys are stopped at BGP session ingress and isolated inside every downstream forwarding and selection path:

- **Ingress route-key enforcement and RFC 7606 compatibility:** Session receive now validates route keys across keyable typed families (EVPN, labeled-unicast, IPv4/IPv6 MPLS-VPN, VPLS, MUP, FlowSpec, and RTC) immediately after RFC 7606 / typed-NLRI edits—enforcing per-AFI IPv4/IPv6 prefix-bit limits (`<= 32` / `<= 128`) on labeled-unicast and MPLS-VPN keys while preserving RFC 8277 Section 2.4's ignore-Compatibility-bits rule on withdrawals and requiring exact 17-octet VPLS bodies, with MCAST-VPN and BGP-LS remaining opaque. Offending peers are reset with BGP NOTIFICATION 3/9 (`Optional Attribute Error`), a warning naming the peer, address family, reason, and `route-hex`, and optional `family` and `route-hex` fields in `show system bad-packets`.
- **Per-item forwarding isolation:** Non-transport errors in policy removals, ordinary/raw batch writes, and ended-source withdrawal writes (`fwdBatchHandler` / `writeEndedWithdrawals`) isolate the failing route only, continuing all sibling routes and withdrawals in the batch without resetting healthy destination sessions. When a forwarded item fails, Ze writes owed withdrawals to the destination peer for any previously advertised routes still owned by that source while leaving other sources' routes intact, accounts exact dropped counts, and emits rate-limited (1/s per `(source, destination)` pair) `doctor-bgp-forward-suppressed` warnings naming the source peer, destination peer, address family, dropped count, and failure cause (`err`).
- **Per-route selected-output completion (`select-routes` / `select-refresh`):** Both direct and plugin-driven selected-route writers return per-route `SelectedRouteResult` entries including `SelectedRefused` (with `SelectedRefusalKey` allowed on `SelectedRouteAbsent`) and `SelectedRetry` so `bgp-rib` settles permanently refused keys (logging a rate-limited warning naming source, peer, family, refusal cause, and `route-hex`) and retries only transient routes without stalling sibling advertisements or withdrawals.

## Corrects

none

## Exposure

Any router running BGP peers configured for EVPN, MPLS labeled-unicast, IPv4/IPv6 MPLS-VPN, or VPLS was exposed: a single configured neighbor sending a frame whose outer NLRI length passed parsing but whose inner key fields were malformed could stall or drop announcements and withdrawals queued behind it for unrelated healthy peers in the same route-server or RIB-selected outbound batch, or cause an unrelated destination session reset when the offending source disconnected. Routers running only IPv4 or IPv6 unicast or multicast were not exposed because RFC 7606 Section 5.3 validation already rejected invalid lengths at ingress.

## Upstream

none

## Asked by

none
