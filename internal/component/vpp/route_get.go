// Design: docs/architecture/fib/fib-vpp-route-ownership.md -- cursor-paginated ip_route_v2_get walker
// Related: conn.go -- Connector.NewStream
//
// WalkIPRoutesV2 walks VPP's IPv4/IPv6 FIB via stateless cursor-paginated
// ip_route_v2_get chunks (~1ms / 512 routes per reply) whenever the connected
// VPP advertises it and the caller supplies OpenStream, yielding VPP main
// thread 0 between chunks so single-threaded forwarding and concurrent control
// plane RPCs do not stall. When OpenStream is nil or VPP does not advertise
// ip_route_v2_get, it falls back cleanly to ip_route_v2_dump.

package vpp

import (
	"context"
	"errors"
	"fmt"

	"go.fd.io/govpp/api"
	"go.fd.io/govpp/binapi/ip"

	zeip "github.com/ze-software/ze/internal/component/vpp/binapi/ip"
)

// RouteGetReplyBufferSize is the GoVPP stream reply queue capacity sized for
// one 512-route ip_route_v2_get chunk plus its final ip_route_v2_get_reply.
const RouteGetReplyBufferSize = 1024

// RouteGetOptions configures WalkIPRoutesV2.
type RouteGetOptions struct {
	// Src filters routes by VPP FIB source ID; 0 matches all sources.
	Src uint8
	// AllTables walks every IPv4 and IPv6 table when true.
	AllTables bool
	// Table selects one VPP table (TableID + IsIP6) when AllTables is false.
	Table ip.IPTable
	// OpenStream opens a dedicated API stream (typically Connector.NewStream with
	// core.WithReplySize(RouteGetReplyBufferSize)). When nil, WalkIPRoutesV2
	// uses ip_route_v2_dump on the supplied channel.
	OpenStream func(context.Context) (api.Stream, error)
	// Lost is checked before opening the stream and before each chunk request.
	Lost func() error
	// OnRecvError is notified (when non-nil) before returning a stream RecvMsg error.
	OnRecvError func(error)
}

// SupportsIPRouteV2Get reports whether ch talks to a VPP (or stub) that
// advertises the chunked ip_route_v2_get API.
func SupportsIPRouteV2Get(ch api.Channel) bool {
	if ch == nil {
		return false
	}
	err := ch.CheckCompatiblity(&zeip.IPRouteV2Get{}, &zeip.IPRouteV2GetReply{}, &zeip.IPRouteV2Details{})
	// refuse-by-default: guards WalkIPRoutesV2 -- VPP without patch 0115 returns compatibility error, selecting ip_route_v2_dump fallback
	return err == nil
}

// WalkIPRoutesV2 invokes each for every matching route. Returning keepGoing=false
// or a non-nil error stops the walk cleanly after draining the current chunk or
// dump reply stream without issuing further requests.
func WalkIPRoutesV2(
	ctx context.Context,
	ch api.Channel,
	opts RouteGetOptions,
	each func(route *ip.IPRouteV2) (keepGoing bool, err error),
) error {
	if each == nil {
		return errors.New("vpp: WalkIPRoutesV2 requires callback")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.OpenStream != nil {
		if SupportsIPRouteV2Get(ch) {
			return walkIPRoutesV2Chunked(ctx, opts, each)
		}
	}
	if ch == nil {
		return errors.New("vpp: WalkIPRoutesV2 requires API channel")
	}
	return walkIPRoutesV2Dump(ch, opts, each)
}

func checkWalkState(ctx context.Context, lost func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if lost != nil {
		if err := lost(); err != nil {
			return err
		}
	}
	return nil
}

func walkIPRoutesV2Chunked(
	ctx context.Context,
	opts RouteGetOptions,
	each func(route *ip.IPRouteV2) (keepGoing bool, err error),
) (retErr error) {
	if err := checkWalkState(ctx, opts.Lost); err != nil {
		return err
	}
	stream, err := opts.OpenStream(ctx)
	if err != nil {
		return fmt.Errorf("ip_route_v2_get stream: %w", err)
	}
	defer func() { retErr = errors.Join(retErr, stream.Close()) }()

	var cursor uint32
	hasPrev := false
	for more := true; more; {
		if err := checkWalkState(ctx, opts.Lost); err != nil {
			return err
		}
		req := &zeip.IPRouteV2Get{
			Cursor:    cursor,
			Src:       opts.Src,
			AllTables: opts.AllTables,
			Table: zeip.IPTable{
				TableID: opts.Table.TableID,
				IsIP6:   opts.Table.IsIP6,
				Name:    opts.Table.Name,
			},
		}
		if err := stream.SendMsg(req); err != nil {
			return fmt.Errorf("ip_route_v2_get cursor %d send: %w", cursor, err)
		}
		nextCursor, chunkMore, keepGoing, err := readRouteGetChunk(stream, cursor, opts.OnRecvError, each)
		if err != nil {
			return err
		}
		more = chunkMore
		if !keepGoing {
			more = false
			continue
		}
		if !more {
			continue
		}
		if nextCursor == ^uint32(0) {
			more = false
			continue
		}
		if nextCursor == 0 {
			return fmt.Errorf("ip_route_v2_get: VPP returned non-advancing cursor %d", nextCursor)
		}
		if hasPrev {
			if nextCursor <= cursor {
				return fmt.Errorf("ip_route_v2_get: cursor did not advance (prev=%d next=%d)", cursor, nextCursor)
			}
		}
		cursor = nextCursor
		hasPrev = true
	}
	return nil
}

func readRouteGetChunk(
	stream api.Stream,
	cursor uint32,
	onRecvError func(error),
	each func(route *ip.IPRouteV2) (keepGoing bool, err error),
) (nextCursor uint32, more, keepGoing bool, err error) {
	keepGoing = true
	var cbErr error
	for {
		msg, recvErr := stream.RecvMsg()
		if recvErr != nil {
			if onRecvError != nil {
				onRecvError(recvErr)
			}
			return 0, false, false, fmt.Errorf("ip_route_v2_get cursor %d: %w", cursor, recvErr)
		}
		switch m := msg.(type) {
		case *zeip.IPRouteV2Details:
			if !keepGoing {
				continue
			}
			if cbErr != nil {
				continue
			}
			converted := ip.IPRouteV2{
				TableID:    m.Route.TableID,
				StatsIndex: m.Route.StatsIndex,
				Prefix:     m.Route.Prefix,
				NPaths:     m.Route.NPaths,
				Src:        m.Route.Src,
				Paths:      m.Route.Paths,
			}
			var cont bool
			cont, cbErr = each(&converted)
			if !cont {
				keepGoing = false
			}
		case *zeip.IPRouteV2GetReply:
			if cbErr != nil {
				return 0, false, false, cbErr
			}
			if !keepGoing {
				return 0, false, false, nil
			}
			if m.Retval == 0 {
				return 0, false, true, nil
			}
			apiErr := api.RetvalToVPPApiError(m.Retval)
			if errors.Is(apiErr, api.EAGAIN) {
				return m.Cursor, true, true, nil
			}
			return 0, false, false, fmt.Errorf("ip_route_v2_get cursor %d: %w", cursor, apiErr)
		default:
			return 0, false, false, fmt.Errorf("ip_route_v2_get cursor %d: unexpected reply %T", cursor, msg)
		}
	}
}

func walkIPRoutesV2Dump(
	ch api.Channel,
	opts RouteGetOptions,
	each func(route *ip.IPRouteV2) (keepGoing bool, err error),
) error {
	if !opts.AllTables {
		_, err := walkIPTableDump(ch, opts.Table, opts.Src, each)
		return err
	}
	tables, err := dumpIPTables(ch)
	if err != nil {
		return err
	}
	for _, table := range tables {
		keepGoing, err := walkIPTableDump(ch, table, opts.Src, each)
		if err != nil {
			return err
		}
		if !keepGoing {
			return nil
		}
	}
	return nil
}

func walkIPTableDump(
	ch api.Channel,
	table ip.IPTable,
	src uint8,
	each func(route *ip.IPRouteV2) (keepGoing bool, err error),
) (bool, error) {
	dump := ch.SendMultiRequest(&ip.IPRouteV2Dump{Src: src, Table: table})
	for {
		details := &ip.IPRouteV2Details{}
		last, err := dump.ReceiveReply(details)
		if err != nil {
			return false, fmt.Errorf("ip_route_v2_dump table %d: %w", table.TableID, err)
		}
		if last {
			return true, nil
		}
		keepGoing, cbErr := each(&details.Route)
		if cbErr != nil {
			if drainErr := drainIPTableDump(dump); drainErr != nil {
				return false, cbErr
			}
			return false, cbErr
		}
		if !keepGoing {
			if drainErr := drainIPTableDump(dump); drainErr != nil {
				return false, fmt.Errorf("ip_route_v2_dump table %d: %w", table.TableID, drainErr)
			}
			return false, nil
		}
	}
}

func drainIPTableDump(dump api.MultiRequestCtx) error {
	for {
		var drain ip.IPRouteV2Details
		last, err := dump.ReceiveReply(&drain)
		if err != nil {
			return err
		}
		if last {
			return nil
		}
	}
}

func dumpIPTables(ch api.Channel) ([]ip.IPTable, error) {
	dump := ch.SendMultiRequest(&ip.IPTableDump{})
	var tables []ip.IPTable
	for {
		details := &ip.IPTableDetails{}
		last, err := dump.ReceiveReply(details)
		if err != nil {
			return nil, fmt.Errorf("ip_table_dump: %w", err)
		}
		if last {
			return tables, nil
		}
		tables = append(tables, details.Table)
	}
}
