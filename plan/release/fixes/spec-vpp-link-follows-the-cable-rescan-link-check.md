# Spec: vpp-link-follows-the-cable-rescan-link-check

| Field | Value |
|-------|-------|
| Status | skeleton |
| Scope | plugin |
| Priority | P1 |
| Subsystem | ospf |
| Release reason | OSPF and IS-IS periodic `RescanInterfaces` timers reopen enabled interfaces every 30 seconds without checking operational link state or VPP withdrawal |
| RFC gaps | - |
| Depends | - |
| Phase | - |
| Handoff | - |
| Updated | 2027-01-02 |

Recovery after compaction: `.claude/rules/post-compaction.md`.

## Task

Handed over from `spec-vpp-link-follows-the-cable` ("Known Limitations", bullet 6):

While Ze is in the post-crash-loop withdrawal wait (`vpp/withdrawn` until `vpp/recovered`) or before a port has carrier, `RescanInterfaces` in OSPF (`internal/plugins/ospf/transport/transport.go`) and IS-IS (`internal/plugins/isis/transport/transport.go`) still attempts to open every enabled interface every 30 seconds (`rescanInterval`) without checking whether Ze's link state is operationally up or VPP is withdrawn.

Investigate checking operational link/withdrawal state in `RescanInterfaces` (on both Linux and VPP) without breaking dropped-`interface/up` queue-overflow self-healing (`B8`).
