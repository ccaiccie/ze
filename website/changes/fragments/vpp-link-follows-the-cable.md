---
spec: vpp-link-follows-the-cable
topic: VPP
feature: interfaces
pages: docs/features/interfaces.md, docs/guide/vpp.md, docs/guide/monitoring.md, docs/research/vpp-deployment-reference.md, docs/architecture/testing/interop.md
compare: none: no comparison page describes how Ze tracks VPP carrier or VLAN link state, and no capability is added
checked: docs/guide/pppoe.md, website/compare/nos/interfaces.md
---

## Before

With `interface backend vpp`, operational link state followed `ADMIN_UP` alone (`detailsToInfo`), so a port with its cable unplugged still reported `up` in `show interface`, on the web page, and in `ze_interface_state`. When VPP sent `sw_interface_event` for a lost link (`Flags=0`) or a restored link (`LINK_UP` without `ADMIN_UP`), `monitor.handleEvent` interpreted the delta flags as full interface state and emitted `interface/down` both when the cable left and when it returned, while VLAN sub-interfaces received no link transitions at all.

A backend reload also held `backendsMu` across `StopMonitor` while `resolver.onLinkEvent` and late-port `EventCreated` subscribers waited for `backendsMu`, and a new monitor started during `vpp/withdrawn` recovery did not query the withdrawal state and announced `up` before the stability wait finished.

## After

- VPP operational `up` (`detailsIsUp`) requires both `ADMIN_UP` and `LINK_UP` in fresh `SwInterfaceDetails`, and non-deletion `sw_interface_event` notifications wake a coalesced connection-bound `runLook` worker (`internal/plugins/iface/vpp/monitor_look.go`) that compares `SwInterfaceDump` against `m.announced` under `publicationMu` to emit `interface/down` and `interface/up` once each for ports and their VLANs while replacing `seenUp` and `LinkHold.ShouldSuppressDown`.
- `internal/component/iface` stores `activeBackendState` in `atomic.Pointer` so link-event and late-port subscribers never take `backendsMu` during a reload, and `internal/component/vpp` exports `IsWithdrawn()` and clears withdrawal before emitting `vpp/recovered` so monitors started during recovery remain silent until recovery completes.
- `test/vpp/vpp-link-follows-the-cable.ci` and `TestVPPLinkFollowsTheCableDeployment` against real VPP v26.06 prove port, active-backup bond, VLAN, and borrowed unnumbered `/32` withdrawal and recovery.

<!-- source: internal/plugins/iface/vpp/query.go -- interfaceUpFlags, detailsIsUp, detailsToInfo -->
<!-- source: internal/plugins/iface/vpp/monitor_look.go -- runLook, lookOnce, vppIsWithdrawn -->
<!-- source: internal/component/iface/backend.go -- activeBackendState, loadActiveBackend -->
<!-- source: internal/component/vpp/doctor_recovery.go -- IsWithdrawn -->
<!-- source: internal/component/vpp/lifecycle.go -- VPPManager.runLifecycleWithOps -->

## Corrects

none

## Exposure

none

## Upstream

none

## Asked by

none
