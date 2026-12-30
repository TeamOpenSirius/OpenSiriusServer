package realtime

import (
	"context"
	"errors"
	"fmt"
	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"time"
)

/////////////////// Circle Hub Lifecycle And Membership ///////////////////

const (
	connKeyCircleJoined    = "circle:joined"
	connKeyCircleGroupName = "circle:group_name"
	connKeyCircleID        = "circle:id"
	connKeyCirclePrincipal = "circle:principal"

	circleMaxHistoryPageSize  = 200
	circleMaxActivityLogCount = 100
	circleMaxMessageLength    = 1000
)

// CircleHub implements MagicOnion ICircleHub over MagicGonion.

type CircleHub struct {
	svc *deps.Deps
	hub *magicgonion.HubBuilder
}

// NewCircleHub constructs and registers all ICircleHub methods from internal/protocol.

func NewCircleHub(svc *deps.Deps) *CircleHub {
	h := &CircleHub{
		svc: svc,
		hub: magicgonion.NewHub(protocol.HubService_ICircleHub),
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
	rawPrincipal, ok := conn.GetItem(connKeyCirclePrincipal)
	if !ok {
		return
	}
	principal, _ := rawPrincipal.(*realtimeSessionPrincipal)
	if principal == nil {
		return
	}
	if err := cleanupRealtimePresence(h.svc, conn.ContextID(), principal.AccountID); err != nil &&
		h.svc != nil && h.svc.Logger != nil {
		h.svc.Logger.Error("CircleHub disconnect cleanup failed",
			zap.String("connection_id", conn.ContextID()),
			zap.Error(err))
	}
}

func circleGroupName(principal *realtimeSessionPrincipal, connectionID string) string {
	if principal != nil && principal.CircleID != nil && *principal.CircleID > 0 {
		return fmt.Sprintf("circle:%d", *principal.CircleID)
	}
	return fmt.Sprintf("circle:unassigned:%s", connectionID)
}

func circleBroadcastToSelf(
	ctx *magicgonion.HubContext,
	groupName string,
	methodName string,
	args ...any,
) {
	if group := ctx.Groups.Get(groupName); group != nil {
		_ = group.BroadcastToSelf(ctx.Conn, methodName, args...)
		return
	}
	_ = ctx.Conn.Push(methodName, args...)
}

func (h *CircleHub) requireJoined(
	ctx *magicgonion.HubContext,
) (*realtimeSessionPrincipal, string, error) {
	joinedValue, ok := ctx.Conn.GetItem(connKeyCircleJoined)
	joined, _ := joinedValue.(bool)
	groupValue, groupOK := ctx.Conn.GetItem(connKeyCircleGroupName)
	groupName, _ := groupValue.(string)
	principalValue, principalOK := ctx.Conn.GetItem(connKeyCirclePrincipal)
	stored, _ := principalValue.(*realtimeSessionPrincipal)
	if !ok || !joined || !groupOK || groupName == "" || !principalOK || stored == nil {
		return nil, "", magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"CircleHub.JoinAsync must be called first.",
		)
	}

	current, err := authenticateRealtime(ctx.Context(), h.svc, ctx.Conn.Headers(), stored)
	if err != nil {
		return nil, "", err
	}
	if current.AccountID != stored.AccountID || current.SessionID != stored.SessionID {
		return nil, "", magicgonion.NewReturnStatusError(
			codes.Unauthenticated,
			"The realtime connection no longer matches the active session.",
		)
	}
	ctx.Conn.SetItem(connKeyCirclePrincipal, current)
	return current, groupName, nil
}

func (h *CircleHub) joinAsync(ctx *magicgonion.HubContext) (any, error) {
	if value, ok := ctx.Conn.GetItem(connKeyCircleJoined); ok {
		if joined, _ := value.(bool); joined {
			principal, groupName, err := h.requireJoined(ctx)
			if err != nil {
				return nil, err
			}
			circleBroadcastToSelf(ctx, groupName, protocol.ICircleHubReceiver_OnJoin)
			if h.svc != nil && h.svc.Logger != nil {
				circleID := int64(0)
				if principal.CircleID != nil {
					circleID = *principal.CircleID
				}
				h.svc.Logger.Info("CircleHub join repeated",
					zap.Int64("account_id", principal.AccountID),
					zap.Int64("circle_id", circleID),
					zap.String("connection_id", ctx.Conn.ContextID()))
			}
			return nil, nil
		}
	}

	principal, err := authenticateRealtime(ctx.Context(), h.svc, ctx.Conn.Headers(), nil)
	if err != nil {
		return nil, err
	}

	groupName := circleGroupName(principal, ctx.Conn.ContextID())
	group := ctx.Groups.Add(groupName, ctx.Conn)
	ctx.Conn.SetItem(connKeyCirclePrincipal, principal)
	ctx.Conn.SetItem(connKeyCircleGroupName, groupName)
	circleID := int64(0)
	if principal.CircleID != nil {
		circleID = *principal.CircleID
	}
	ctx.Conn.SetItem(connKeyCircleID, circleID)
	if err := registerRealtimePresence(
		ctx.Context(),
		h.svc,
		ctx.Conn.ContextID(),
		principal.AccountID,
		realtimeHubKindCircle,
	); err != nil {
		return nil, err
	}
	ctx.Conn.SetItem(connKeyCircleJoined, true)

	if h.svc != nil && h.svc.Logger != nil {
		h.svc.Logger.Info("CircleHub joined",
			zap.String("connection_id", ctx.Conn.ContextID()),
			zap.Int64("account_id", principal.AccountID),
			zap.Int64("circle_id", circleID),
			zap.String("group", groupName))
	}

	// The recovered 2.31.0 receiver throws from OnJoinStatus, so only OnJoin is sent.
	_ = group.BroadcastToSelf(ctx.Conn, protocol.ICircleHubReceiver_OnJoin)
	return nil, nil
}

func (h *CircleHub) resolveActiveCircleID(
	ctx context.Context,
	accountID int64,
) (*int64, error) {
	if h.svc == nil || h.svc.DB == nil {
		return nil, errors.New("realtime database unavailable")
	}
	var circleID int64
	err := h.svc.DB.WithContext(ctx).
		Table("circle_members AS m").
		Select("m.circle_id").
		Joins("JOIN circles AS c ON c.id = m.circle_id").
		Where("m.user_id = ? AND m.is_active = ? AND c.is_active = ?", accountID, true, true).
		Order("m.circle_id ASC").
		Limit(1).
		Scan(&circleID).Error
	if err != nil {
		return nil, err
	}
	if circleID <= 0 {
		return nil, nil
	}
	return &circleID, nil
}

type circleActivityLogRow struct {
	ID                     int64  `gorm:"column:id"`
	ActorHashUserID        string `gorm:"column:actor_hash_user_id"`
	ActorName              string `gorm:"column:actor_name"`
	MainCharacterMasterID  int64  `gorm:"column:main_character_master_id"`
	DisplayAwakeningStatus bool   `gorm:"column:display_awakening_status"`
	LogType                int32  `gorm:"column:log_type"`
	LogValue               string `gorm:"column:log_value"`
	LoggedAt               int64  `gorm:"column:logged_at"`
}

/////////////////// Chat RPC Handlers ///////////////////

func (h *CircleHub) getActivityLogsAsync(ctx *magicgonion.HubContext) (any, error) {
	principal, _, err := h.requireJoined(ctx)
	if err != nil {
		return nil, err
	}
	circleID, err := h.resolveActiveCircleID(ctx.Context(), principal.AccountID)
	if err != nil {
		return nil, err
	}
	if circleID == nil {
		return []*protocol.ActivityLogResult{}, nil
	}
	if principal.CircleID != nil &&
		*principal.CircleID > 0 &&
		*principal.CircleID != *circleID {
		return []*protocol.ActivityLogResult{}, nil
	}

	var rows []circleActivityLogRow
	err = h.svc.DB.WithContext(ctx.Context()).
		Table("realtime_circle_activity_logs").
		Select(`
			id, actor_hash_user_id, actor_name, main_character_master_id,
			display_awakening_status, log_type, log_value, logged_at
		`).
		Where("circle_id = ?", *circleID).
		Order("id DESC").
		Limit(circleMaxActivityLogCount).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}

	result := make([]*protocol.ActivityLogResult, 0, len(rows))
	for index := len(rows) - 1; index >= 0; index-- {
		row := rows[index]
		result = append(result, &protocol.ActivityLogResult{
			UserId:                 row.ActorHashUserID,
			UserName:               row.ActorName,
			MainMCharacterId:       row.MainCharacterMasterID,
			DisplayAwakeningStatus: row.DisplayAwakeningStatus,
			LogType:                protocol.ActivityLogTypes(row.LogType),
			LogValue:               row.LogValue,
			ActivityLogId:          row.ID,
			LoggedAt:               time.UnixMilli(row.LoggedAt).UTC(),
		})
	}
	return result, nil
}
