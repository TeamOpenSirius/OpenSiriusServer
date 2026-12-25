package realtime

import (
	"sync"

	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
)

const (
	commonGroupName     = "common"
	connKeyCommonJoined = "common:joined"
)

// CommonHub implements MagicOnion ICommonHub over MagicGonion.
type CommonHub struct {
	svc *service.Container
	hub *magicgonion.HubBuilder

	mu      sync.RWMutex
	members map[string]struct{}
}

// NewCommonHub constructs and registers all ICommonHub methods from pkg/protocol.
func NewCommonHub(svc *service.Container) *CommonHub {
	h := &CommonHub{
		svc:     svc,
		hub:     magicgonion.NewHub(protocol.HubService_ICommonHub),
		members: make(map[string]struct{}),
	}

	h.hub.OnDisconnected(h.onDisconnected)
	h.hub.Handle(protocol.ICommonHub_JoinAsync, h.joinAsync)
	h.hub.Handle(protocol.ICommonHub_GetMultiLiveInvitationsFromFriendAsync, h.getMultiLiveInvitationsFromFriendAsync)
	return h
}

// Builder returns the underlying MagicGonion HubBuilder.
func (h *CommonHub) Builder() *magicgonion.HubBuilder { return h.hub }

func (h *CommonHub) onDisconnected(conn *magicgonion.Connection) {
	h.mu.Lock()
	delete(h.members, conn.ContextID())
	h.mu.Unlock()
}

func (h *CommonHub) requireJoined(ctx *magicgonion.HubContext) error {
	if v, ok := ctx.Conn.GetItem(connKeyCommonJoined); ok {
		if joined, _ := v.(bool); joined {
			return nil
		}
	}
	return magicgonion.NewReturnStatusError(
		codes.FailedPrecondition,
		"CommonHub.JoinAsync must be called first.",
	)
}

func (h *CommonHub) joinAsync(ctx *magicgonion.HubContext) (any, error) {
	group := ctx.Groups.Add(commonGroupName, ctx.Conn)
	ctx.Conn.SetItem(connKeyCommonJoined, true)

	h.mu.Lock()
	h.members[ctx.Conn.ContextID()] = struct{}{}
	h.mu.Unlock()

	if h.svc != nil && h.svc.Logger != nil {
		h.svc.Logger.Info("CommonHub joined",
			zap.String("connection_id", ctx.Conn.ContextID()))
	}

	_ = group.BroadcastToSelf(ctx.Conn, protocol.ICommonHubReceiver_OnJoin)
	return nil, nil
}

func (h *CommonHub) getMultiLiveInvitationsFromFriendAsync(ctx *magicgonion.HubContext) (any, error) {
	if err := h.requireJoined(ctx); err != nil {
		return nil, err
	}
	return []*protocol.MultiLiveInvitation{}, nil
}
