# Spec: vpp-link-follows-the-cable-withdrawn-outside-monitor

| Field | Value |
|-------|-------|
| Status | skeleton |
| Scope | plugin |
| Priority | P1 |
| Subsystem | vpp |
| Release reason | If VPP dies during a backend reload gap or mid-apply after a restart, interfaces and addresses already announced up stay up for routing protocols until `vpp/recovered` |
| RFC gaps | - |
| Depends | - |
| Phase | - |
| Handoff | - |
| Updated | 2027-01-02 |

Recovery after compaction: `.claude/rules/post-compaction.md`.

## Task

Handed over from `spec-vpp-link-follows-the-cable` ("Known Limitations", bullets 7 and 8):

1. If VPP dies after a backend reload closes the old monitor and before the new monitor starts, `vpp/withdrawn` is delivered to no monitor. Interfaces and addresses previously announced up remain `up` for routing protocols until `vpp/recovered`.
2. If VPP dies in the middle of the config apply after a VPP restart, only the interfaces created so far receive `interface/down` on `vpp/withdrawn`.

Likely direction noted in `spec-vpp-link-follows-the-cable`: store the announced interface names/states and addresses outside `monitor` on `vppBackendImpl`, parallel to `activeWaitedWithoutMonitor` / `waitedBeforeMonitor` (`internal/plugins/iface/vpp/monitor.go`), so `vpp/withdrawn` withdraws every previously announced interface and address even when no monitor is running or the apply stopped mid-pass.
