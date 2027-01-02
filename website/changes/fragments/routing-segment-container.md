---
change: routing-segment-container
topic: Config
---

## Before

Shared Segment Routing SRv6 locators lived under a top-level `segment-routing`
configuration block (`segment-routing { srv6 { locator <name> { ... } } }`), and
`fib vpp` referenced them at `/segment-routing/srv6/locator/<name>`.

## After

Shared Segment Routing configuration now lives under `routing { segment { ... } }`
(`routing { segment { srv6 { locator <name> { ... } } } }`), alongside
`routing { table ... }` and `routing { rule ... }`. `fib vpp` locator references,
CLI paths (`set routing segment srv6 locator ...`), doctor messages, and guides
use the new path, and the old top-level `segment-routing` block is refused.
OSPF-scoped `ospf { segment-routing { ... } }` and `show ospf [ipv6] segment-routing`
are unchanged.

## Corrects

none

## Exposure

none

## Upstream

none

## Asked by

none
