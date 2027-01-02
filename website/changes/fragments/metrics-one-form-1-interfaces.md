---
spec: metrics-one-form-1-interfaces
topic: Telemetry
feature: interfaces
pages: docs/features/interfaces.md, docs/guide/monitoring.md, docs/guide/configuration.md, docs/guide/network-instances.md, docs/plugin-development/metrics.md, docs/plugin-development/protocol.md
compare: none: docs/comparison.md and website/compare/* carry no interface metric names (verified by search and reading)
checked: docs/guide/pppoe.md, website/compare/nos/architecture.md, website/compare/nos/interfaces.md, website/compare/nos/products.md, website/compare/nos/services.md, website/developers/index.md, website/labs/pppoe-interop/index.html, website/use-cases/fttp-cpe/index.md
---

## Before

Interface, DHCP, Router Advertisement, PPPoE client, and network-instance metrics used separate per-feature metric names (`ze_interface_rx_*`, `ze_interface_tx_*`, `ze_iface_dhcp_address_held`, `ze_iface_delegated_prefixes_held`, `ze_iface_ra_*`, `ze_iface_link_*`, `ze_iface_carrier_resyncs_total`, `ze_iface_config_apply_started_total`, `ze_pppoe_client_ipv6cp_opened`, `ze_pppoe_client_renegotiations_total`) with inconsistent label keys (`name` vs `interface`). Configured interfaces whose network card was absent disappeared from scrapes, listing failures left stale numbers looking healthy, DHCP could not distinguish waiting for a first lease from losing an address, and forked plugins had no state withdrawal on process death or restart.

## After

All 27 child-1 interface, network-instance, and daemon metrics use one Prometheus form: `ze_interface_state` and measurement metrics (`ze_interface_bytes_total`, `ze_interface_packets_total`, `ze_interface_errors_total`, `ze_interface_drops_total`, `ze_interface_events_total`, `ze_interface_messages_total`, `ze_interface_members`, `ze_interface_prefixes`) carrying `about` (`traffic`, `link`, `bond`, `dhcp`, `dhcpv6`, `delegated-prefix`, `router-advertisement`, `pppoe-client`, `pppoe-ipv6cp`), alongside `ze_network_instance_state`/`ze_network_instance_interfaces` (`about="interfaces"`) and `ze_daemon_state`/`ze_daemon_events_total`/`ze_daemon_applies_total` (`about="link-resync"`, `about="interfaces"`, `about="dhcp-auto"`). Configured objects stay in every scrape with explicit states (`waiting`, `present`, `missing`, `disabled`, `unreadable`, `not-configured`), forked subprocess plugins carry subjects across `metrics-publish` up to 262,144 series and turn `unreadable` on crash, and `./le commit create` refuses new metric registrations outside the form (`docs/plugin-development/metric-names.tsv`). Scraping 1,000 interfaces (63,000 `ze_interface_*` lines) completes in 130.0 ms on Apple M4 Max.

## Corrects

none

## Exposure

none

## Upstream

none

## Asked by

none
