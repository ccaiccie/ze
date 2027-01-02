// Design: docs/architecture/fib/fib-vpp-route-ownership.md -- cursor-paginated route dumps
// Related: routesource.go -- dumpSourceRoutesFrom, dumpSourceRoutesChunked
//
// VALIDATES: chunked ip_route_v2_get pagination across multiple EAGAIN chunks,
// empty FIB handling, zero-match intermediate cursor advances, non-advancing cursor
// refusal, context cancellation between chunks, connection-loss abort, non-EAGAIN
// VPP errors, and ip_route_v2_dump fallback when unpatched or without openStream.
package fibvpp

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.fd.io/govpp/api"
	"go.fd.io/govpp/binapi/fib_types"
	"go.fd.io/govpp/binapi/ip"
	"go.fd.io/govpp/binapi/ip_types"

	zeip "github.com/ze-software/ze/internal/component/vpp/binapi/ip"
)

type fakeRouteGetChunk struct {
	wantCursor uint32
	details    []zeip.IPRouteV2Details
	reply      zeip.IPRouteV2GetReply
	recvErr    error
}

type fakeRouteGetStream struct {
	ctx    context.Context
	chunks []fakeRouteGetChunk
	index  int
	queue  []api.Message
	closed bool
	sent   []*zeip.IPRouteV2Get
}

func (s *fakeRouteGetStream) Context() context.Context {
	if s.ctx != nil {
		return s.ctx
	}
	return context.Background()
}

func (s *fakeRouteGetStream) Close() error {
	s.closed = true
	return nil
}

func (s *fakeRouteGetStream) SendMsg(msg api.Message) error {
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
	if !req.AllTables {
		return errors.New("expected AllTables=true")
	}
	s.queue = s.queue[:0]
	if chunk.recvErr == nil {
		for i := range chunk.details {
			detail := chunk.details[i]
			s.queue = append(s.queue, &detail)
		}
		reply := chunk.reply
		s.queue = append(s.queue, &reply)
	}
	return nil
}

func (s *fakeRouteGetStream) RecvMsg() (api.Message, error) {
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

type chunkCompatChannel struct {
	*testChannel
	incompatible bool
}

func (c *chunkCompatChannel) CheckCompatiblity(msgs ...api.Message) error {
	if c.incompatible {
		return &api.CompatibilityError{IncompatibleMessages: []string{"ip_route_v2_get"}}
	}
	return c.testChannel.CheckCompatiblity(msgs...)
}

func zeRouteDetail(table uint32, pfx string) zeip.IPRouteV2Details {
	parsed := netip.MustParsePrefix(pfx)
	return zeip.IPRouteV2Details{
		Route: zeip.IPRouteV2{
			TableID: table,
			Prefix:  toVPPPrefix(parsed),
			NPaths:  1,
			Src:     testRouteSourceID,
			Paths: []fib_types.FibPath{{
				Type: fib_types.FIB_API_PATH_TYPE_DROP,
			}},
		},
	}
}

func TestDumpSourceRoutesChunkedPaginationAndZeroMatchChunks(t *testing.T) {
	stream := &fakeRouteGetStream{
		chunks: []fakeRouteGetChunk{
			{
				wantCursor: 0,
				details: []zeip.IPRouteV2Details{
					zeRouteDetail(0, "10.1.0.0/24"),
				},
				reply: zeip.IPRouteV2GetReply{Retval: int32(api.EAGAIN), Cursor: 17},
			},
			{
				wantCursor: 17,
				details:    nil, // sparse chunk with zero matching entries
				reply:      zeip.IPRouteV2GetReply{Retval: int32(api.EAGAIN), Cursor: 99},
			},
			{
				wantCursor: 99,
				details: []zeip.IPRouteV2Details{
					zeRouteDetail(testInstanceOne, "2001:db8:42::/64"),
				},
				reply: zeip.IPRouteV2GetReply{Retval: 0, Cursor: ^uint32(0)},
			},
		},
	}

	var got []ipRouteKey
	ch := &chunkCompatChannel{testChannel: &testChannel{}}
	err := dumpSourceRoutesFrom(t.Context(), ch, func(context.Context) (api.Stream, error) {
		return stream, nil
	}, func() bool { return false }, testRouteSourceID, func(key ipRouteKey, route *ip.IPRouteV2) {
		got = append(got, key)
		assert.Equal(t, uint8(testRouteSourceID), route.Src)
	})
	require.NoError(t, err)
	assert.True(t, stream.closed)
	assert.Equal(t, []ipRouteKey{
		{table: 0, prefix: netip.MustParsePrefix("10.1.0.0/24")},
		{table: testInstanceOne, prefix: netip.MustParsePrefix("2001:db8:42::/64")},
	}, got)
	require.Len(t, stream.sent, 3)
}

func TestDumpSourceRoutesChunkedEmptyFIB(t *testing.T) {
	stream := &fakeRouteGetStream{
		chunks: []fakeRouteGetChunk{
			{
				wantCursor: 0,
				reply:      zeip.IPRouteV2GetReply{Retval: 0, Cursor: ^uint32(0)},
			},
		},
	}
	ch := &chunkCompatChannel{testChannel: &testChannel{}}
	called := 0
	err := dumpSourceRoutesFrom(t.Context(), ch, func(context.Context) (api.Stream, error) {
		return stream, nil
	}, nil, testRouteSourceID, func(ipRouteKey, *ip.IPRouteV2) {
		called++
	})
	require.NoError(t, err)
	assert.Zero(t, called)
	assert.True(t, stream.closed)
}

func TestDumpSourceRoutesChunkedRefusesNonAdvancingCursor(t *testing.T) {
	for name, cursors := range map[string][]zeip.IPRouteV2GetReply{
		"zero-on-first": {
			{Retval: int32(api.EAGAIN), Cursor: 0},
		},
		"repeated-later": {
			{Retval: int32(api.EAGAIN), Cursor: 10},
			{Retval: int32(api.EAGAIN), Cursor: 10},
		},
	} {
		t.Run(name, func(t *testing.T) {
			chunks := make([]fakeRouteGetChunk, 0, len(cursors))
			want := uint32(0)
			for _, rep := range cursors {
				chunks = append(chunks, fakeRouteGetChunk{wantCursor: want, reply: rep})
				want = rep.Cursor
			}
			stream := &fakeRouteGetStream{chunks: chunks}
			ch := &chunkCompatChannel{testChannel: &testChannel{}}
			err := dumpSourceRoutesFrom(t.Context(), ch, func(context.Context) (api.Stream, error) {
				return stream, nil
			}, nil, testRouteSourceID, func(ipRouteKey, *ip.IPRouteV2) {})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "cursor")
			assert.True(t, stream.closed)
		})
	}
}

func TestDumpSourceRoutesChunkedErrorsAndCancellation(t *testing.T) {
	t.Run("context-canceled-between-chunks", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		stream := &fakeRouteGetStream{
			ctx: ctx,
			chunks: []fakeRouteGetChunk{
				{
					wantCursor: 0,
					details:    []zeip.IPRouteV2Details{zeRouteDetail(0, "10.0.0.0/24")},
					reply:      zeip.IPRouteV2GetReply{Retval: int32(api.EAGAIN), Cursor: 5},
				},
				{wantCursor: 5, reply: zeip.IPRouteV2GetReply{Retval: 0, Cursor: ^uint32(0)}},
			},
		}
		ch := &chunkCompatChannel{testChannel: &testChannel{}}
		err := dumpSourceRoutesFrom(ctx, ch, func(context.Context) (api.Stream, error) {
			return stream, nil
		}, nil, testRouteSourceID, func(ipRouteKey, *ip.IPRouteV2) {
			cancel()
		})
		require.ErrorIs(t, err, context.Canceled)
		assert.Len(t, stream.sent, 1)
		assert.True(t, stream.closed)
	})

	t.Run("connection-lost-mid-dump", func(t *testing.T) {
		lostNow := false
		stream := &fakeRouteGetStream{
			chunks: []fakeRouteGetChunk{
				{
					wantCursor: 0,
					details:    []zeip.IPRouteV2Details{zeRouteDetail(0, "10.0.0.0/24")},
					reply:      zeip.IPRouteV2GetReply{Retval: int32(api.EAGAIN), Cursor: 5},
				},
				{wantCursor: 5, reply: zeip.IPRouteV2GetReply{Retval: 0, Cursor: ^uint32(0)}},
			},
		}
		ch := &chunkCompatChannel{testChannel: &testChannel{}}
		err := dumpSourceRoutesFrom(t.Context(), ch, func(context.Context) (api.Stream, error) {
			return stream, nil
		}, func() bool { return lostNow }, testRouteSourceID, func(ipRouteKey, *ip.IPRouteV2) {
			lostNow = true
		})
		require.ErrorIs(t, err, errConnectionLost)
		assert.Len(t, stream.sent, 1)
		assert.True(t, stream.closed)
	})

	t.Run("non-eagain-vpp-error", func(t *testing.T) {
		stream := &fakeRouteGetStream{
			chunks: []fakeRouteGetChunk{
				{wantCursor: 0, reply: zeip.IPRouteV2GetReply{Retval: int32(api.INVALID_VALUE), Cursor: ^uint32(0)}},
			},
		}
		ch := &chunkCompatChannel{testChannel: &testChannel{}}
		err := dumpSourceRoutesFrom(t.Context(), ch, func(context.Context) (api.Stream, error) {
			return stream, nil
		}, nil, testRouteSourceID, func(ipRouteKey, *ip.IPRouteV2) {})
		require.ErrorIs(t, err, api.INVALID_VALUE)
		assert.True(t, stream.closed)
	})

	t.Run("invalid-prefix-af-refused", func(t *testing.T) {
		stream := &fakeRouteGetStream{
			chunks: []fakeRouteGetChunk{
				{
					wantCursor: 0,
					details: []zeip.IPRouteV2Details{{
						Route: zeip.IPRouteV2{
							TableID: 0,
							Prefix:  ip_types.Prefix{Address: ip_types.Address{Af: ip_types.AddressFamily(99)}},
						},
					}},
					reply: zeip.IPRouteV2GetReply{Retval: 0, Cursor: ^uint32(0)},
				},
			},
		}
		ch := &chunkCompatChannel{testChannel: &testChannel{}}
		err := dumpSourceRoutesFrom(t.Context(), ch, func(context.Context) (api.Stream, error) {
			return stream, nil
		}, nil, testRouteSourceID, func(ipRouteKey, *ip.IPRouteV2) {})
		require.Error(t, err)
		assert.True(t, stream.closed)
	})
}

func TestDumpSourceRoutesFallsBackToLegacyDumpWhenUnavailable(t *testing.T) {
	prefix := netip.MustParsePrefix("10.55.0.0/24")
	vpp := &testChannel{
		ipTables: []ip.IPTable{{TableID: 0, IsIP6: false}},
		ipDump: []ip.IPRouteV2{{
			TableID: 0,
			Prefix:  toVPPPrefix(prefix),
			Src:     testRouteSourceID,
		}},
	}

	t.Run("incompatible-vpp", func(t *testing.T) {
		ch := &chunkCompatChannel{testChannel: vpp, incompatible: true}
		streamCalled := false
		var got []ipRouteKey
		err := dumpSourceRoutesFrom(t.Context(), ch, func(context.Context) (api.Stream, error) {
			streamCalled = true
			return nil, errors.New("should not open stream")
		}, nil, testRouteSourceID, func(key ipRouteKey, _ *ip.IPRouteV2) {
			got = append(got, key)
		})
		require.NoError(t, err)
		assert.False(t, streamCalled)
		assert.Equal(t, []ipRouteKey{{table: 0, prefix: prefix}}, got)
	})

	t.Run("nil-stream-opener", func(t *testing.T) {
		ch := &chunkCompatChannel{testChannel: vpp}
		var got []ipRouteKey
		err := dumpSourceRoutesFrom(t.Context(), ch, nil, nil, testRouteSourceID, func(key ipRouteKey, _ *ip.IPRouteV2) {
			got = append(got, key)
		})
		require.NoError(t, err)
		assert.Equal(t, []ipRouteKey{{table: 0, prefix: prefix}}, got)
	})
}
