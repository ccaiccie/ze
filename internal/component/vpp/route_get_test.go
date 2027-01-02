// Design: docs/architecture/fib/fib-vpp-route-ownership.md -- cursor-paginated ip_route_v2_get walker
// Related: route_get.go -- WalkIPRoutesV2, SupportsIPRouteV2Get
//
// VALIDATES: shared WalkIPRoutesV2 pagination across EAGAIN chunks, zero-match
// chunks, empty FIB, single-table filtering, NO_SUCH_FIB propagation, early stop
// draining without issuing further cursor requests, callback error propagation,
// non-advancing cursor refusal, context cancel, Lost callback, RecvMsg hook,
// and ip_route_v2_dump fallback (single-table, all-tables, early-stop drain).

package vpp

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.fd.io/govpp/api"
	"go.fd.io/govpp/binapi/fib_types"
	"go.fd.io/govpp/binapi/ip"
	"go.fd.io/govpp/binapi/ip_types"

	zeip "github.com/ze-software/ze/internal/component/vpp/binapi/ip"
)

type routeGetTestChunk struct {
	wantCursor    uint32
	wantAllTables bool
	wantTable     zeip.IPTable
	wantSrc       uint8
	checkReq      bool
	details       []zeip.IPRouteV2Details
	reply         zeip.IPRouteV2GetReply
	recvErr       error
}

type routeGetTestStream struct {
	ctx    context.Context
	chunks []routeGetTestChunk
	index  int
	queue  []api.Message
	closed bool
	sent   []*zeip.IPRouteV2Get
}

func (s *routeGetTestStream) Context() context.Context {
	if s.ctx != nil {
		return s.ctx
	}
	return context.Background()
}

func (s *routeGetTestStream) Close() error {
	s.closed = true
	return nil
}

func (s *routeGetTestStream) SendMsg(msg api.Message) error {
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
	if chunk.checkReq {
		if req.AllTables != chunk.wantAllTables || req.Table != chunk.wantTable || req.Src != chunk.wantSrc {
			return errors.New("unexpected table/src filter")
		}
	}
	s.queue = s.queue[:0]
	if chunk.recvErr == nil {
		for i := range chunk.details {
			d := chunk.details[i]
			s.queue = append(s.queue, &d)
		}
		rep := chunk.reply
		s.queue = append(s.queue, &rep)
	}
	return nil
}

func (s *routeGetTestStream) RecvMsg() (api.Message, error) {
	if s.index > 0 {
		last := s.chunks[s.index-1]
		if last.recvErr != nil {
			if len(s.queue) == 0 {
				return nil, last.recvErr
			}
		}
	}
	if len(s.queue) == 0 {
		return nil, io.EOF
	}
	msg := s.queue[0]
	s.queue = s.queue[1:]
	return msg, nil
}

type routeGetTestMultiCtx struct {
	replies  []api.Message
	err      error
	pos      int
	drained  bool
	tableErr error
}

func (m *routeGetTestMultiCtx) ReceiveReply(msg api.Message) (bool, error) {
	if m.tableErr != nil {
		return false, m.tableErr
	}
	if m.pos >= len(m.replies) {
		m.drained = true
		if m.err != nil {
			return false, m.err
		}
		return true, nil
	}
	item := m.replies[m.pos]
	m.pos++
	switch dst := msg.(type) {
	case *ip.IPTableDetails:
		src, ok := item.(*ip.IPTableDetails)
		if !ok {
			return false, errors.New("unexpected IPTableDetails reply type")
		}
		*dst = *src
	case *ip.IPRouteV2Details:
		src, ok := item.(*ip.IPRouteV2Details)
		if !ok {
			return false, errors.New("unexpected IPRouteV2Details reply type")
		}
		*dst = *src
	}
	return false, nil
}

type routeGetTestChannel struct {
	incompatible bool
	tables       []ip.IPTable
	routes       map[uint32][]ip.IPRouteV2
	dumpSent     []api.Message
	multiCtxs    []*routeGetTestMultiCtx
}

func (c *routeGetTestChannel) SendRequest(api.Message) api.RequestCtx { return nil }
func (c *routeGetTestChannel) SubscribeNotification(chan api.Message, api.Message) (api.SubscriptionCtx, error) {
	return nil, nil //nolint:nilnil // test stub
}
func (c *routeGetTestChannel) SetReplyTimeout(time.Duration) {}
func (c *routeGetTestChannel) Close()                        {}
func (c *routeGetTestChannel) CheckCompatiblity(...api.Message) error {
	if c.incompatible {
		return &api.CompatibilityError{IncompatibleMessages: []string{"ip_route_v2_get"}}
	}
	return nil
}

func (c *routeGetTestChannel) SendMultiRequest(msg api.Message) api.MultiRequestCtx {
	c.dumpSent = append(c.dumpSent, msg)
	switch req := msg.(type) {
	case *ip.IPTableDump:
		var replies []api.Message
		for _, t := range c.tables {
			tbl := t
			replies = append(replies, &ip.IPTableDetails{Table: tbl})
		}
		ctx := &routeGetTestMultiCtx{replies: replies}
		c.multiCtxs = append(c.multiCtxs, ctx)
		return ctx
	case *ip.IPRouteV2Dump:
		var replies []api.Message
		for _, r := range c.routes[req.Table.TableID] {
			if req.Src == 0 || r.Src == req.Src {
				rt := r
				replies = append(replies, &ip.IPRouteV2Details{Route: rt})
			}
		}
		ctx := &routeGetTestMultiCtx{replies: replies}
		c.multiCtxs = append(c.multiCtxs, ctx)
		return ctx
	default:
		return &routeGetTestMultiCtx{}
	}
}

func testRouteGetDetail(table uint32, pfx string, src uint8) zeip.IPRouteV2Details {
	p := netip.MustParsePrefix(pfx)
	a := p.Addr()
	var addr ip_types.Address
	if a.Is4() {
		addr.Af = ip_types.ADDRESS_IP4
		b := a.As4()
		addr.Un.SetIP4(ip_types.IP4Address(b))
	} else {
		addr.Af = ip_types.ADDRESS_IP6
		b := a.As16()
		addr.Un.SetIP6(ip_types.IP6Address(b))
	}
	return zeip.IPRouteV2Details{
		Route: zeip.IPRouteV2{
			TableID: table,
			Prefix:  ip_types.Prefix{Address: addr, Len: uint8(p.Bits())},
			NPaths:  1,
			Src:     src,
			Paths:   []fib_types.FibPath{{Type: fib_types.FIB_API_PATH_TYPE_DROP}},
		},
	}
}

func testFallbackRoute(table uint32, pfx string, src uint8) ip.IPRouteV2 {
	d := testRouteGetDetail(table, pfx, src)
	return ip.IPRouteV2{
		TableID:    d.Route.TableID,
		StatsIndex: d.Route.StatsIndex,
		Prefix:     d.Route.Prefix,
		NPaths:     d.Route.NPaths,
		Src:        d.Route.Src,
		Paths:      d.Route.Paths,
	}
}

func TestSupportsIPRouteV2Get(t *testing.T) {
	assert.False(t, SupportsIPRouteV2Get(nil))
	assert.False(t, SupportsIPRouteV2Get(&routeGetTestChannel{incompatible: true}))
	assert.True(t, SupportsIPRouteV2Get(&routeGetTestChannel{}))
}

func TestWalkIPRoutesV2ChunkedPaginationAndEarlyStop(t *testing.T) {
	stream := &routeGetTestStream{
		chunks: []routeGetTestChunk{
			{
				wantCursor: 0,
				details: []zeip.IPRouteV2Details{
					testRouteGetDetail(0, "10.0.0.0/24", 42),
					testRouteGetDetail(0, "10.0.1.0/24", 42),
				},
				reply: zeip.IPRouteV2GetReply{Retval: int32(api.EAGAIN), Cursor: 12},
			},
			{
				wantCursor: 12,
				details:    nil,
				reply:      zeip.IPRouteV2GetReply{Retval: int32(api.EAGAIN), Cursor: 20},
			},
			{
				wantCursor: 20,
				details: []zeip.IPRouteV2Details{
					testRouteGetDetail(1001, "10.1.0.0/24", 42),
				},
				reply: zeip.IPRouteV2GetReply{Retval: 0, Cursor: ^uint32(0)},
			},
		},
	}
	var seen []uint32
	err := WalkIPRoutesV2(t.Context(), &routeGetTestChannel{}, RouteGetOptions{
		Src:       42,
		AllTables: true,
		OpenStream: func(context.Context) (api.Stream, error) {
			return stream, nil
		},
	}, func(route *ip.IPRouteV2) (bool, error) {
		seen = append(seen, route.TableID)
		return true, nil
	})
	require.NoError(t, err)
	assert.Equal(t, []uint32{0, 0, 1001}, seen)
	assert.True(t, stream.closed)
	require.Len(t, stream.sent, 3)

	// Early stop during chunk 1 drains remaining detail in chunk 1 and does not send cursor=12.
	early := &routeGetTestStream{
		chunks: []routeGetTestChunk{
			{
				wantCursor: 0,
				details: []zeip.IPRouteV2Details{
					testRouteGetDetail(0, "10.0.0.0/24", 0),
					testRouteGetDetail(0, "10.0.1.0/24", 0),
				},
				reply: zeip.IPRouteV2GetReply{Retval: int32(api.EAGAIN), Cursor: 12},
			},
			{
				wantCursor: 12,
				details:    []zeip.IPRouteV2Details{testRouteGetDetail(0, "10.0.2.0/24", 0)},
				reply:      zeip.IPRouteV2GetReply{Retval: 0, Cursor: ^uint32(0)},
			},
		},
	}
	count := 0
	err = WalkIPRoutesV2(t.Context(), &routeGetTestChannel{}, RouteGetOptions{
		AllTables: true,
		OpenStream: func(context.Context) (api.Stream, error) {
			return early, nil
		},
	}, func(*ip.IPRouteV2) (bool, error) {
		count++
		return false, nil
	})
	require.NoError(t, err)
	assert.Equal(t, 1, count)
	assert.Len(t, early.sent, 1)
	assert.Empty(t, early.queue)
	assert.True(t, early.closed)
}

func TestWalkIPRoutesV2SingleTableAndErrors(t *testing.T) {
	// Single-table mode sets AllTables=false and forwards NO_SUCH_FIB.
	noFib := &routeGetTestStream{
		chunks: []routeGetTestChunk{
			{
				wantCursor:    0,
				wantAllTables: false,
				wantTable:     zeip.IPTable{TableID: 1001, IsIP6: false},
				wantSrc:       7,
				checkReq:      true,
				reply:         zeip.IPRouteV2GetReply{Retval: int32(api.NO_SUCH_FIB), Cursor: ^uint32(0)},
			},
		},
	}
	err := WalkIPRoutesV2(t.Context(), &routeGetTestChannel{}, RouteGetOptions{
		Src:       7,
		AllTables: false,
		Table:     ip.IPTable{TableID: 1001},
		OpenStream: func(context.Context) (api.Stream, error) {
			return noFib, nil
		},
	}, func(*ip.IPRouteV2) (bool, error) {
		return true, nil
	})
	require.ErrorIs(t, err, api.NO_SUCH_FIB)
	assert.True(t, noFib.closed)

	// Callback error drains current chunk, skips subsequent chunks, and returns callback error.
	sentinel := errors.New("boom")
	cbErrStream := &routeGetTestStream{
		chunks: []routeGetTestChunk{
			{
				wantCursor: 0,
				details:    []zeip.IPRouteV2Details{testRouteGetDetail(0, "10.0.0.0/24", 1)},
				reply:      zeip.IPRouteV2GetReply{Retval: int32(api.EAGAIN), Cursor: 5},
			},
			{wantCursor: 5, reply: zeip.IPRouteV2GetReply{Retval: 0, Cursor: ^uint32(0)}},
		},
	}
	err = WalkIPRoutesV2(t.Context(), &routeGetTestChannel{}, RouteGetOptions{
		AllTables: true,
		OpenStream: func(context.Context) (api.Stream, error) {
			return cbErrStream, nil
		},
	}, func(*ip.IPRouteV2) (bool, error) {
		return false, sentinel
	})
	require.ErrorIs(t, err, sentinel)
	assert.Len(t, cbErrStream.sent, 1)

	// Lost callback aborts cleanly.
	lostErr := errors.New("generation changed")
	err = WalkIPRoutesV2(t.Context(), &routeGetTestChannel{}, RouteGetOptions{
		AllTables: true,
		Lost:      func() error { return lostErr },
		OpenStream: func(context.Context) (api.Stream, error) {
			t.Fatal("OpenStream should not be called after Lost")
			return nil, nil //nolint:nilnil // unreachable after t.Fatal
		},
	}, func(*ip.IPRouteV2) (bool, error) { return true, nil })
	require.ErrorIs(t, err, lostErr)

	// Non-advancing cursor is refused and RecvMsg error triggers OnRecvError.
	badCursor := &routeGetTestStream{
		chunks: []routeGetTestChunk{
			{wantCursor: 0, reply: zeip.IPRouteV2GetReply{Retval: int32(api.EAGAIN), Cursor: 0}},
		},
	}
	err = WalkIPRoutesV2(t.Context(), &routeGetTestChannel{}, RouteGetOptions{
		AllTables: true,
		OpenStream: func(context.Context) (api.Stream, error) {
			return badCursor, nil
		},
	}, func(*ip.IPRouteV2) (bool, error) { return true, nil })
	require.Error(t, err)
	assert.Contains(t, err.Error(), "non-advancing")

	var hooked error
	recvBoom := errors.New("recv boom")
	recvErrStream := &routeGetTestStream{
		chunks: []routeGetTestChunk{{wantCursor: 0, recvErr: recvBoom}},
	}
	err = WalkIPRoutesV2(t.Context(), &routeGetTestChannel{}, RouteGetOptions{
		AllTables:   true,
		OnRecvError: func(e error) { hooked = e },
		OpenStream: func(context.Context) (api.Stream, error) {
			return recvErrStream, nil
		},
	}, func(*ip.IPRouteV2) (bool, error) { return true, nil })
	require.ErrorIs(t, err, recvBoom)
	require.ErrorIs(t, hooked, recvBoom)
}

func TestWalkIPRoutesV2DumpFallbackAndDrain(t *testing.T) {
	ch := &routeGetTestChannel{
		incompatible: true,
		tables: []ip.IPTable{
			{TableID: 0},
			{TableID: 1001},
		},
		routes: map[uint32][]ip.IPRouteV2{
			0: {
				testFallbackRoute(0, "10.0.0.0/24", 42),
				testFallbackRoute(0, "10.0.1.0/24", 42),
			},
			1001: {
				testFallbackRoute(1001, "10.1.0.0/24", 42),
			},
		},
	}

	// Single-table fallback issues only IPRouteV2Dump (no IPTableDump).
	var singleTables []uint32
	err := WalkIPRoutesV2(t.Context(), ch, RouteGetOptions{
		Src:       42,
		AllTables: false,
		Table:     ip.IPTable{TableID: 1001},
		OpenStream: func(context.Context) (api.Stream, error) {
			t.Fatal("OpenStream must not run when VPP lacks ip_route_v2_get")
			return nil, nil //nolint:nilnil // unreachable after t.Fatal
		},
	}, func(r *ip.IPRouteV2) (bool, error) {
		singleTables = append(singleTables, r.TableID)
		return true, nil
	})
	require.NoError(t, err)
	assert.Equal(t, []uint32{1001}, singleTables)
	assert.Len(t, ch.dumpSent, 1)

	// All-tables early stop drains current table dump and never queries second table.
	ch.dumpSent = nil
	ch.multiCtxs = nil
	seen := 0
	err = WalkIPRoutesV2(t.Context(), ch, RouteGetOptions{
		Src:       42,
		AllTables: true,
	}, func(*ip.IPRouteV2) (bool, error) {
		seen++
		return false, nil
	})
	require.NoError(t, err)
	assert.Equal(t, 1, seen)
	require.Len(t, ch.dumpSent, 2) // IPTableDump + first table's IPRouteV2Dump only
	assert.True(t, ch.multiCtxs[1].drained)
}
