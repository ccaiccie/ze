# Spec: vpp-link-follows-the-cable-external-deletion

| Field | Value |
|-------|-------|
| Status | skeleton |
| Scope | plugin |
| Priority | P1 |
| Subsystem | vpp |
| Release reason | Externally deleted VPP interfaces whose `sw_if_index` event is dropped by GoVPP or evicted by `evictMissingLocked` stay `up` indefinitely or emit `interface/down` under a synthetic `sw_if_index_<N>` name |
| RFC gaps | - |
| Depends | - |
| Phase | - |
| Handoff | - |
| Updated | 2027-01-02 |

Recovery after compaction: `.claude/rules/post-compaction.md`.

## Task

Handed over from `spec-vpp-link-follows-the-cable` ("Known Limitations", bullets 4 and 5):

1. GoVPP can drop `sw_interface_event` notifications (64-slot buffer overflow in `sendNotifications`, or deletion while Ze has no API connection to VPP) for an interface deleted in VPP outside Ze. Because `lookOnce` (`internal/plugins/iface/vpp/monitor_look.go`) leaves indices absent from `SwInterfaceDump` to the deletion path (AC-23), an external deletion whose event is dropped never emits `interface/down` or `addr-removed`.
2. When Ze itself detects first that such an interface is gone (`evictMissingLocked` in `internal/plugins/iface/vpp/ifacevpp.go`), it removes the entry from `b.names` before the deletion notification is processed, so the subsequent `interface/down` falls back to `sw_if_index_<idx>` instead of the configured interface name.
