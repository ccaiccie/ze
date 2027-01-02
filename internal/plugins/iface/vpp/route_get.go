// Design: docs/features/interfaces.md -- chunked ip_route_v2_get route readback
// Related: ifacevpp.go -- channelSet and openRouteStream on backendState
// Related: apply_view.go -- commitView tracks generation loss and missed answers
// Related: fib.go -- ListKernelRoutes
// Related: vrf.go -- flushInstanceTableRoutes
// Related: wireguard_routes.go -- dumpWireguardRoutes

package ifacevpp

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.fd.io/govpp/api"
	"go.fd.io/govpp/binapi/ip"

	"github.com/ze-software/ze/internal/component/iface"
	vppcomp "github.com/ze-software/ze/internal/component/vpp"
)

const routeGetWalkTimeout = 30 * time.Second

func (b *vppBackendImpl) routeStreamOpener() func(context.Context) (api.Stream, error) {
	if b.backendState == nil {
		return nil
	}
	b.chMu.Lock()
	opener := b.openRouteStream
	b.chMu.Unlock()
	return opener
}

func (b *vppBackendImpl) walkIPRoutesV2(
	ctx context.Context,
	opts vppcomp.RouteGetOptions,
	each func(route *ip.IPRouteV2) (keepGoing bool, err error),
) error {
	opener := b.routeStreamOpener()
	if opener == nil {
		return vppcomp.WalkIPRoutesV2(ctx, b.ch, opts, each)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	bounded, cancel := context.WithTimeout(ctx, routeGetWalkTimeout)
	defer cancel()

	if b.view != nil {
		return b.walkIPRoutesV2InView(ctx, bounded, opener, opts, each)
	}
	if set, ok := b.ch.(*channelSet); ok {
		return b.walkIPRoutesV2OnSet(ctx, bounded, set, opener, opts, each)
	}
	opts.OpenStream = opener
	return vppcomp.WalkIPRoutesV2(bounded, b.ch, opts, each)
}

func (b *vppBackendImpl) walkIPRoutesV2InView(
	callerCtx, bounded context.Context,
	opener func(context.Context) (api.Stream, error),
	opts vppcomp.RouteGetOptions,
	each func(route *ip.IPRouteV2) (keepGoing bool, err error),
) error {
	set, generation, err := b.view.connect()
	if err != nil {
		return err
	}
	opts.Lost = func() error {
		return set.lost(generation)
	}
	opts.OpenStream = guardedRouteStreamOpener(opener, set, generation)
	err = vppcomp.WalkIPRoutesV2(bounded, b.ch, opts, each)
	return b.view.fail(set.explain(generation, explainRouteGetError(callerCtx, err)))
}

func (b *vppBackendImpl) walkIPRoutesV2OnSet(
	callerCtx, bounded context.Context,
	set *channelSet,
	opener func(context.Context) (api.Stream, error),
	opts vppcomp.RouteGetOptions,
	each func(route *ip.IPRouteV2) (keepGoing bool, err error),
) error {
	generation, err := set.connection()
	if err != nil {
		return err
	}
	opts.Lost = func() error {
		return set.lost(generation)
	}
	opts.OpenStream = guardedRouteStreamOpener(opener, set, generation)
	err = vppcomp.WalkIPRoutesV2(bounded, b.ch, opts, each)
	return set.explain(generation, explainRouteGetError(callerCtx, err))
}

func guardedRouteStreamOpener(
	opener func(context.Context) (api.Stream, error),
	set *channelSet,
	generation uint64,
) func(context.Context) (api.Stream, error) {
	return func(streamCtx context.Context) (api.Stream, error) {
		stream, openErr := opener(streamCtx)
		if openErr != nil {
			return nil, openErr
		}
		if gone := set.lost(generation); gone != nil {
			return nil, errors.Join(gone, stream.Close())
		}
		return stream, nil
	}
}

func explainRouteGetError(callerCtx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if callerCtx.Err() != nil {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		iface.CountBackendTimeout()
		return fmt.Errorf("%w within %s: %w", iface.ErrBackendTimeout, routeGetWalkTimeout, err)
	}
	return err
}
