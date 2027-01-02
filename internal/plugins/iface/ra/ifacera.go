// Design: docs/features/interfaces.md -- Router Advertisement sender for a LAN unit
//
// Package ifacera sends IPv6 Router Advertisements on a configured interface
// unit, so hosts on the link autoconfigure addresses, learn a default router,
// and learn resolvers. The interface component parses the configuration and
// decides which senders run, owns the metrics subject (router-advertisement),
// and counts periodic and solicited advertisements; this package owns the
// socket, the timers, and the Router Solicitation answers.
package ifacera
