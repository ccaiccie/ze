// Design: docs/features/interfaces.md -- chunked ip_route_v2_get route readback
// Related: route_get.go -- walkIPRoutesV2, walkIPRoutesV2InView, explainRouteGetError
//
// VALIDATES: iface/vpp ListKernelRoutes (including early stop on limit),
// dumpWireguardRoutes (AllTables=true across multiple chunks without
// IPTableDump), flushInstanceTableRoutes (NO_SUCH_FIB tolerance and route
// deletions), and commitView generation-loss handling over ip_route_v2_get
// streams.

package ifacevpp

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"sync"
	"testing"
	"time"

	"go.fd.io/govpp/api"
	"go.fd.io/govpp/binapi/fib"
	"go.fd.io/govpp/binapi/fib_types"
	"go.fd.io/govpp/binapi/ip"
	"go.fd.io/govpp/binapi/ip_types"

	"github.com/ze-software/ze/internal/component/iface"
	vppcomp "github.com/ze-software/ze/internal/component/vpp"
	zeip "github.com/ze-software/ze/internal/component/vpp/binapi/ip"
	"github.com/ze-software/ze/internal/core/networkinstance"
)

type ifaceRouteGetChunk struct {
	wantCursor uint32
	details    []zeip.IPRouteV2Details
	reply      zeip.IPRouteV2GetReply
}

type ifaceRouteGetStream struct {
	chunks []ifaceRouteGetChunk
	index  int
	queue  []api.Message
	closed bool
	sent   []*zeip.IPRouteV2Get
}

func (s *ifaceRouteGetStream) Context() context.Context { return context.Background() }
func (s *ifaceRouteGetStream) Close() error             { s.closed = true; return nil }

func (s *ifaceRouteGetStream) SendMsg(msg api.Message) error {
	req, ok := msg.(*zeip.IPRouteV2Get)
	if !ok {
		return errors.New("unexpected request message")
	}
	s.sent = append(s.sent, req)
	if s.index >= len(s.chunks) {
		return io.EOF
	}
	chunk := s.chunks[s.index]
	s.index++
	if req.Cursor != chunk.wantCursor {
		return errors.New("unexpected cursor")
	}
	s.queue = s.queue[:0]
	for i := range chunk.details {
		d := chunk.details[i]
		s.queue = append(s.queue, &d)
	}
	rep := chunk.reply
	s.queue = append(s.queue, &rep)
	return nil
}

func (s *ifaceRouteGetStream) RecvMsg() (api.Message, error) {
	if len(s.queue) == 0 {
		return nil, io.EOF
	}
	msg := s.queue[0]
	s.queue = s.queue[1:]
	return msg, nil
}

type ifaceRouteGetChannel struct {
	mu           sync.Mutex
	tableDumps   int
	sources      []fib.FibSourceDetails
	delRoutes    []*ip.IPRouteAddDelV2
	failDelRoute error
}

func (c *ifaceRouteGetChannel) CheckCompatiblity(...api.Message) error { return nil }
func (c *ifaceRouteGetChannel) SetReplyTimeout(time.Duration)          {}
func (c *ifaceRouteGetChannel) Close()                                 {}
func (c *ifaceRouteGetChannel) SubscribeNotification(chan api.Message, api.Message) (api.SubscriptionCtx, error) {
	return nil, nil //nolint:nilnil // test stub
}

func (c *ifaceRouteGetChannel) SendRequest(msg api.Message) api.RequestCtx {
	c.mu.Lock()
	defer c.mu.Unlock()
	if req, ok := msg.(*ip.IPRouteAddDelV2); ok {
		copied := *req
		c.delRoutes = append(c.delRoutes, &copied)
		return &ifaceRouteGetReqCtx{err: c.failDelRoute}
	}
	return &ifaceRouteGetReqCtx{err: errors.New("unexpected SendRequest")}
}

type ifaceRouteGetReqCtx struct {
	err error
}

func (r *ifaceRouteGetReqCtx) ReceiveReply(msg api.Message) error {
	if r.err != nil {
		return r.err
	}
	if rep, ok := msg.(*ip.IPRouteAddDelV2Reply); ok {
		*rep = ip.IPRouteAddDelV2Reply{}
	}
	return nil
}

func (c *ifaceRouteGetChannel) SendMultiRequest(msg api.Message) api.MultiRequestCtx {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch msg.(type) {
	case *fib.FibSourceDump:
		return &vrfFibSourceMultiCtx{items: c.sources}
	case *ip.IPTableDump:
		c.tableDumps++
		return &vrfTableMultiCtx{}
	default:
		return &vrfTableMultiCtx{}
	}
}

func ifaceTestRouteDetail(table uint32, pfx, nh string, src uint8) zeip.IPRouteV2Details {
	parsed := netip.MustParsePrefix(pfx)
	var pfxAddr ip_types.Address
	var nhProto fib_types.FibPathNhProto
	var nhAddr fib_types.FibPathNh
	if parsed.Addr().Is4() {
		pfxAddr.Af = ip_types.ADDRESS_IP4
		pfxAddr.Un.SetIP4(ip_types.IP4Address(parsed.Addr().As4()))
		nhProto = fib_types.FIB_API_PATH_NH_PROTO_IP4
		nhAddr.Address.SetIP4(ip_types.IP4Address(netip.MustParseAddr(nh).As4()))
	} else {
		pfxAddr.Af = ip_types.ADDRESS_IP6
		pfxAddr.Un.SetIP6(ip_types.IP6Address(parsed.Addr().As16()))
		nhProto = fib_types.FIB_API_PATH_NH_PROTO_IP6
		nhAddr.Address.SetIP6(ip_types.IP6Address(netip.MustParseAddr(nh).As16()))
	}
	return zeip.IPRouteV2Details{
		Route: zeip.IPRouteV2{
			TableID: table,
			Prefix:  ip_types.Prefix{Address: pfxAddr, Len: uint8(parsed.Bits())},
			NPaths:  1,
			Src:     src,
			Paths: []fib_types.FibPath{{
				Type:      fib_types.FIB_API_PATH_TYPE_NORMAL,
				Proto:     nhProto,
				SwIfIndex: ^uint32(0),
				Nh:        nhAddr,
			}},
		},
	}
}

func TestIfaceVPPListKernelRoutesChunkedAndLimit(t *testing.T) {
	ch := &ifaceRouteGetChannel{}
	stream := &ifaceRouteGetStream{
		chunks: []ifaceRouteGetChunk{
			{
				wantCursor: 0,
				details: []zeip.IPRouteV2Details{
					ifaceTestRouteDetail(0, "10.0.0.0/24", "192.0.2.1", 5),
					ifaceTestRouteDetail(0, "10.0.1.0/24", "192.0.2.1", 5),
				},
				reply: zeip.IPRouteV2GetReply{Retval: int32(api.EAGAIN), Cursor: 4},
			},
			{
				wantCursor: 4,
				details: []zeip.IPRouteV2Details{
					ifaceTestRouteDetail(0, "10.0.2.0/24", "192.0.2.1", 5),
				},
				reply: zeip.IPRouteV2GetReply{Retval: 0, Cursor: ^uint32(0)},
			},
		},
	}
	state := &backendState{
		names:           newNameMap(),
		chReady:         true,
		openRouteStream: func(context.Context) (api.Stream, error) { return stream, nil },
	}
	seedPopulate(state)
	b := &vppBackendImpl{backendState: state, ch: ch}

	// limit=1 stops on the first matching entry inside chunk 1 without asking for cursor=4 or IPv6.
	limited, err := b.ListKernelRoutes(networkinstance.Ref{}, "", 1)
	if err != nil {
		t.Fatalf("ListKernelRoutes(limit=1): %v", err)
	}
	if len(limited) != 1 || limited[0].Destination != "10.0.0.0/24" {
		t.Fatalf("ListKernelRoutes(limit=1) = %+v", limited)
	}
	if len(stream.sent) != 1 {
		t.Fatalf("sent %d requests under limit=1, want 1", len(stream.sent))
	}
	if !stream.closed {
		t.Fatal("stream was not closed after ListKernelRoutes")
	}

	// Full unbounded read gets IPv4 (2 chunks) + IPv6 (1 empty chunk).
	full := &ifaceRouteGetStream{
		chunks: []ifaceRouteGetChunk{
			{
				wantCursor: 0,
				details:    []zeip.IPRouteV2Details{ifaceTestRouteDetail(0, "10.0.0.0/24", "192.0.2.1", 5)},
				reply:      zeip.IPRouteV2GetReply{Retval: int32(api.EAGAIN), Cursor: 4},
			},
			{
				wantCursor: 4,
				details:    []zeip.IPRouteV2Details{ifaceTestRouteDetail(0, "10.0.2.0/24", "192.0.2.1", 5)},
				reply:      zeip.IPRouteV2GetReply{Retval: 0, Cursor: ^uint32(0)},
			},
			{
				wantCursor: 0,
				details:    []zeip.IPRouteV2Details{ifaceTestRouteDetail(0, "2001:db8::/64", "2001:db8::1", 5)},
				reply:      zeip.IPRouteV2GetReply{Retval: 0, Cursor: ^uint32(0)},
			},
		},
	}
	b.openRouteStream = func(context.Context) (api.Stream, error) { return full, nil }
	all, err := b.ListKernelRoutes(networkinstance.Ref{}, "", 0)
	if err != nil {
		t.Fatalf("ListKernelRoutes(unbounded): %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("ListKernelRoutes(unbounded) len = %d, want 3", len(all))
	}
	if ch.tableDumps != 0 {
		t.Fatalf("unexpected IPTableDump calls = %d", ch.tableDumps)
	}
}

func seedPopulate(state *backendState) {
	state.populate.Do(func() {})
}

func TestIfaceVPPDumpWireguardRoutesChunked(t *testing.T) {
	ch := &ifaceRouteGetChannel{}
	stream := &ifaceRouteGetStream{
		chunks: []ifaceRouteGetChunk{
			{
				wantCursor: 0,
				details:    []zeip.IPRouteV2Details{ifaceTestRouteDetail(0, "10.10.0.0/24", "10.0.0.2", 42)},
				reply:      zeip.IPRouteV2GetReply{Retval: int32(api.EAGAIN), Cursor: 7},
			},
			{
				wantCursor: 7,
				details:    []zeip.IPRouteV2Details{ifaceTestRouteDetail(1001, "10.20.0.0/24", "10.0.0.3", 42)},
				reply:      zeip.IPRouteV2GetReply{Retval: 0, Cursor: ^uint32(0)},
			},
		},
	}
	b := &vppBackendImpl{
		backendState: &backendState{
			names:           newNameMap(),
			openRouteStream: func(context.Context) (api.Stream, error) { return stream, nil },
		},
		ch: ch,
	}

	got, err := b.dumpWireguardRoutes(42)
	if err != nil {
		t.Fatalf("dumpWireguardRoutes: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("dumpWireguardRoutes len = %d, want 2 (%+v)", len(got), got)
	}
	if ch.tableDumps != 0 {
		t.Fatalf("unexpected IPTableDump calls = %d", ch.tableDumps)
	}
	if len(stream.sent) != 2 || !stream.sent[0].AllTables || stream.sent[0].Src != 42 {
		t.Fatalf("unexpected requests sent: %+v", stream.sent)
	}
}

func TestIfaceVPPFlushInstanceTableRoutesAndViewGenerationLoss(t *testing.T) {
	ch := &ifaceRouteGetChannel{}
	stream := &ifaceRouteGetStream{
		chunks: []ifaceRouteGetChunk{
			{
				wantCursor: 0,
				reply:      zeip.IPRouteV2GetReply{Retval: int32(api.NO_SUCH_FIB), Cursor: ^uint32(0)},
			},
			{
				wantCursor: 0,
				details:    []zeip.IPRouteV2Details{ifaceTestRouteDetail(1001, "10.99.0.0/24", "192.0.2.9", 7)},
				reply:      zeip.IPRouteV2GetReply{Retval: 0, Cursor: ^uint32(0)},
			},
		},
	}
	b := &vppBackendImpl{
		backendState: &backendState{
			names:           newNameMap(),
			openRouteStream: func(context.Context) (api.Stream, error) { return stream, nil },
		},
		ch: ch,
	}

	// First source returns NO_SUCH_FIB (skipped); second returns one route to delete.
	if err := b.flushInstanceTableRoutes(ip.IPTable{TableID: 1001}, []uint8{6, 7}, 0, false); err != nil {
		t.Fatalf("flushInstanceTableRoutes: %v", err)
	}
	if len(ch.delRoutes) != 1 || ch.delRoutes[0].IsAdd || ch.delRoutes[0].Route.Src != 7 {
		t.Fatalf("unexpected route deletions: %+v", ch.delRoutes)
	}

	// commitView records ErrBackendNotConnected when connection generation changes before/during stream read.
	gen := uint64(1)
	set := newChannelSet(ch, func() (api.Channel, error) { return ch, nil })
	set.generation = func() (uint64, error) { return gen, nil }
	state := &backendState{
		names:           newNameMap(),
		chReady:         true,
		firstGeneration: 1,
		openRouteStream: func(context.Context) (api.Stream, error) {
			gen = 2
			return &ifaceRouteGetStream{}, nil
		},
	}
	root := &vppBackendImpl{backendState: state, ch: set}
	view, ok := root.OpenCommitView().(*commitView)
	if !ok {
		t.Fatalf("OpenCommitView() = %T, want *commitView", root.OpenCommitView())
	}
	t.Cleanup(func() {
		if closeErr := view.Close(); closeErr != nil {
			t.Errorf("view.Close(): %v", closeErr)
		}
	})

	err := view.walkIPRoutesV2(t.Context(), vppcomp.RouteGetOptions{Table: ip.IPTable{TableID: 0}}, func(*ip.IPRouteV2) (bool, error) {
		return true, nil
	})
	if !errors.Is(err, iface.ErrBackendNotConnected) {
		t.Fatalf("walkIPRoutesV2 err = %v, want ErrBackendNotConnected", err)
	}
	if !errors.Is(view.MissingAnswer(), iface.ErrBackendNotConnected) {
		t.Fatalf("view.MissingAnswer() = %v, want ErrBackendNotConnected", view.MissingAnswer())
	}
}
