# Raw BGP injector for the EVPN malformed-key session-reset scenario.
#
# It waits for GoBGP's fence prefix (10.20.0.0/24), announces a valid IPv4
# control route (10.10.0.0/24) so Ze's relay to GoBGP is verified, waits two
# KEEPALIVEs for the checker to observe 10.10.0.0/24 in GoBGP, and then sends
# an EVPN Type 5 UPDATE whose outer Length is 34 (0x22) and inner IP Prefix
# Length is 33 (0x21 > 32). Ze resets ONLY this peer with NOTIFICATION 3/9.
#
# ASN is pinned via inject-args (--asn 65004); NEXT_HOP is 172.30.0.9.
option=tcp_connections:value=1
option=bind:value=0.0.0.0
option=timeout:value=240s

# BARRIER 1 -- 10.20.0.0/24 added by GoBGP proves GoBGP and Ze are Established.
expect=bgp:conn=1:seq=1:contains=180A1400

# (1) Control IPv4 route 10.10.0.0/24 (AS_PATH [65004], NEXT_HOP 172.30.0.9).
action=send:conn=1:seq=2:hex=FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF002F02000000144001010040020602010000FDEC400304AC1E0009180A0A00

# BARRIER 2 -- two of Ze's KEEPALIVEs give the checker its window to observe
# 10.10.0.0/24 on GoBGP before the malformed EVPN Type 5 route arrives.
expect=bgp:conn=1:seq=3:hex=FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF001304
expect=bgp:conn=1:seq=4:hex=FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF001304

# (2) Malformed-key EVPN Type 5 (outer len 34, inner IP Prefix Length 33 = 0x21).
action=send:conn=1:seq=5:hex=FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF0054020000003D4001010040020602010000FDEC800E2D00194604AC1E00090005220000FC00000000080000000000000000000000000000210A01020000000000000641

# Expect a 69-byte (0x0045) NOTIFICATION 3/9 carrying the MP_REACH_NLRI EVPN header;
# prefix stops before the dynamically renumbered lab /24 NEXT_HOP octets while Ze's
# bad-packets and log assertions verify the full route-hex bytes.
expect=bgp:conn=1:seq=6:prefix=FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF0045030309800E2D00194604
