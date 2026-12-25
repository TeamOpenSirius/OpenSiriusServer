package realtime

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
)

const (
	connKeyCircleJoined    = "circle:joined"
	connKeyCircleGroupName = "circle:group_name"
	connKeyCircleID        = "circle:id"
)

// CircleHub implements MagicOnion ICircleHub over MagicGonion.
type CircleHub struct {
	svc *service.Container
	hub *magicgonion.HubBuilder

	nextChatID atomic.Int64

	mu       sync.RWMutex
	chats    map[int64][]*protocol.CircleChatResult
	readChat map[string]int64
}

// NewCircleHub constructs and registers all ICircleHub methods from pkg/protocol.
func NewCircleHub(svc *service.Container) *CircleHub {
	h := &CircleHub{
		svc:      svc,
		hub:      magicgonion.NewHub(protocol.HubService_ICircleHub),
		chats:    make(map[int64][]*protocol.CircleChatResult),
		readChat: make(map[string]int64),
	}

	h.hub.OnDisconnected(h.onDisconnected)
	h.hub.Handle(protocol.ICircleHub_JoinAsync, h.joinAsync)
	h.hub.Handle(protocol.ICircleHub_TrySendChatAsync, h.trySendChatAsync)
	h.hub.Handle(protocol.ICircleHub_GetChatsAsync, h.getChatsAsync)
	h.hub.Handle(protocol.ICircleHub_GetReadChatAsync, h.getReadChatAsync)
	h.hub.Handle(protocol.ICircleHub_SaveReadChatAsync, h.saveReadChatAsync)
	h.hub.Handle(protocol.ICircleHub_DeleteChatAsync, h.deleteChatAsync)
	h.hub.Handle(protocol.ICircleHub_GetActivityLogsAsync, h.getActivityLogsAsync)
	return h
}

// Builder returns the underlying MagicGonion HubBuilder.
func (h *CircleHub) Builder() *magicgonion.HubBuilder { return h.hub }

func (h *CircleHub) onDisconnected(conn *magicgonion.Connection) {
	if h.svc != nil && h.svc.Logger != nil {
		h.svc.Logger.Debug("CircleHub disconnected",
			zap.String("connection_id", conn.ContextID()))
	}
}

func (h *CircleHub) requireJoined(ctx *magicgonion.HubContext) (int64, string, error) {
	v, ok := ctx.Conn.GetItem(connKeyCircleJoined)
	if !ok {
		return 0, "", magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"CircleHub.JoinAsync must be called first.",
		)
	}
	if joined, _ := v.(bool); !joined {
		return 0, "", magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"CircleHub.JoinAsync must be called first.",
		)
	}
	circleID, _ := ctx.Conn.GetItem(connKeyCircleID)
	groupName, _ := ctx.Conn.GetItem(connKeyCircleGroupName)
	cid, _ := circleID.(int64)
	gname, _ := groupName.(string)
	return cid, gname, nil
}

func (h *CircleHub) joinAsync(ctx *magicgonion.HubContext) (any, error) {
	var circleID int64
	groupName := fmt.Sprintf("circle:unassigned:%s", ctx.Conn.ContextID())
	if rawCircleID, ok := ctx.Conn.GetItem(connKeyCircleID); ok {
		if cid, ok := rawCircleID.(int64); ok && cid > 0 {
			circleID = cid
			groupName = fmt.Sprintf("circle:%d", cid)
		}
	}

	group := ctx.Groups.Add(groupName, ctx.Conn)
	ctx.Conn.SetItem(connKeyCircleJoined, true)
	ctx.Conn.SetItem(connKeyCircleID, circleID)
	ctx.Conn.SetItem(connKeyCircleGroupName, groupName)

	if h.svc != nil && h.svc.Logger != nil {
		h.svc.Logger.Info("CircleHub joined",
			zap.String("connection_id", ctx.Conn.ContextID()),
			zap.Int64("circle_id", circleID),
			zap.String("group", groupName))
	}

	// Only OnJoin is sent (matches 2.31.0 client receiver behavior).
	_ = group.BroadcastToSelf(ctx.Conn, protocol.ICircleHubReceiver_OnJoin)
	return nil, nil
}

func (h *CircleHub) trySendChatAsync(ctx *magicgonion.HubContext) (any, error) {
	circleID, groupName, err := h.requireJoined(ctx)
	if err != nil {
		return nil, err
	}

	var payload protocol.CircleChatPayload
	if err := ctx.DecodeArgs(&payload); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid chat payload: %v", err))
	}

	if len([]rune(payload.Message)) > 200 {
		return &protocol.CircleChatSendResult{
			ErrorCode: protocol.CircleChatSendErrorCodes_LongWordLength,
		}, nil
	}

	chatID := h.nextChatID.Add(1)
	mainCharID := payload.MainMCharacterId
	displayAwakening := payload.DisplayAwakeningStatus
	chat := &protocol.CircleChatResult{
		ChatId:                 chatID,
		UserId:                 ctx.Conn.ContextID(),
		Message:                payload.Message,
		StampId:                payload.StampId,
		SendTime:               time.Now().UTC(),
		ChatType:               protocol.CircleChatTypes_Default,
		UserName:               payload.UserName,
		MainMCharacterId:       &mainCharID,
		DisplayAwakeningStatus: &displayAwakening,
		MentionHashUserId:      payload.MentionHashUserId,
		IconFrameMasterId:      payload.IconFrameMasterId,
	}

	h.mu.Lock()
	h.chats[circleID] = append(h.chats[circleID], chat)
	h.mu.Unlock()

	if group := ctx.Groups.Get(groupName); group != nil {
		_ = group.Broadcast(protocol.ICircleHubReceiver_OnReceiveChat, chat)
	}

	return &protocol.CircleChatSendResult{
		ErrorCode: protocol.CircleChatSendErrorCodes_None,
	}, nil
}

func (h *CircleHub) getChatsAsync(ctx *magicgonion.HubContext) (any, error) {
	circleID, _, err := h.requireJoined(ctx)
	if err != nil {
		return nil, err
	}

	var lastCircleChatID *int64
	_ = ctx.DecodeArgs(&lastCircleChatID)

	h.mu.RLock()
	all := h.chats[circleID]
	result := make([]*protocol.CircleChatResult, 0, len(all))
	for _, c := range all {
		if lastCircleChatID != nil && c.ChatId <= *lastCircleChatID {
			continue
		}
		result = append(result, c)
	}
	h.mu.RUnlock()

	return result, nil
}

func (h *CircleHub) getReadChatAsync(ctx *magicgonion.HubContext) (any, error) {
	circleID, _, err := h.requireJoined(ctx)
	if err != nil {
		return nil, err
	}

	h.mu.RLock()
	lastRead := h.readChat[ctx.Conn.ContextID()]
	var latest int64
	if all := h.chats[circleID]; len(all) > 0 {
		latest = all[len(all)-1].ChatId
	}
	h.mu.RUnlock()

	return &protocol.CircleReadChat{
		LastReadChatId: lastRead,
		LatestChatId:   latest,
	}, nil
}

func (h *CircleHub) saveReadChatAsync(ctx *magicgonion.HubContext) (any, error) {
	circleID, groupName, err := h.requireJoined(ctx)
	if err != nil {
		return nil, err
	}

	var lastReadChatID int64
	if err := ctx.DecodeArgs(&lastReadChatID); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid lastReadChatId: %v", err))
	}

	h.mu.Lock()
	h.readChat[ctx.Conn.ContextID()] = lastReadChatID
	var latest int64
	if all := h.chats[circleID]; len(all) > 0 {
		latest = all[len(all)-1].ChatId
	}
	h.mu.Unlock()

	read := &protocol.CircleReadChat{
		LastReadChatId: lastReadChatID,
		LatestChatId:   latest,
	}
	if group := ctx.Groups.Get(groupName); group != nil {
		_ = group.BroadcastToSelf(ctx.Conn, protocol.ICircleHubReceiver_OnReceiveReadChat, read)
	}
	return nil, nil
}

func (h *CircleHub) deleteChatAsync(ctx *magicgonion.HubContext) (any, error) {
	circleID, groupName, err := h.requireJoined(ctx)
	if err != nil {
		return nil, err
	}

	var chatID int64
	if err := ctx.DecodeArgs(&chatID); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid chatId: %v", err))
	}

	deleted := false
	h.mu.Lock()
	all := h.chats[circleID]
	for i, c := range all {
		if c.ChatId == chatID {
			h.chats[circleID] = append(all[:i], all[i+1:]...)
			deleted = true
			break
		}
	}
	h.mu.Unlock()

	if deleted {
		if group := ctx.Groups.Get(groupName); group != nil {
			_ = group.Broadcast(protocol.ICircleHubReceiver_OnDeleteChat, chatID)
		}
	}
	return nil, nil
}

func (h *CircleHub) getActivityLogsAsync(ctx *magicgonion.HubContext) (any, error) {
	if _, _, err := h.requireJoined(ctx); err != nil {
		return nil, err
	}
	return []*protocol.ActivityLogResult{}, nil
}
