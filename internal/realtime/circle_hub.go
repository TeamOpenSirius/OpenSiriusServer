package realtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/TeamOpenSirius/OpenSiriusServer/pkg/protocol"
	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
)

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
	svc *service.Container
	hub *magicgonion.HubBuilder
}

// NewCircleHub constructs and registers all ICircleHub methods from pkg/protocol.
func NewCircleHub(svc *service.Container) *CircleHub {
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

type circleChatRow struct {
	ID                     int64   `gorm:"column:id"`
	SenderHashUserID       string  `gorm:"column:sender_hash_user_id"`
	Message                string  `gorm:"column:message"`
	StampMasterID          *int64  `gorm:"column:stamp_master_id"`
	ChatType               int32   `gorm:"column:chat_type"`
	SenderName             string  `gorm:"column:sender_name"`
	MainCharacterMasterID  *int64  `gorm:"column:main_character_master_id"`
	DisplayAwakeningStatus *bool   `gorm:"column:display_awakening_status"`
	MentionHashUserID      *string `gorm:"column:mention_hash_user_id"`
	IconFrameMasterID      int64   `gorm:"column:icon_frame_master_id"`
	SentAt                 int64   `gorm:"column:sent_at"`
}

func circleCloneInt64(value *int64) *int64 {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func circleCloneBool(value *bool) *bool {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func (row circleChatRow) toProtocol() *protocol.CircleChatResult {
	message := row.Message
	if strings.TrimSpace(message) == "" {
		switch protocol.CircleChatTypes(row.ChatType) {
		case protocol.CircleChatTypes_JoinCircle:
			message = row.SenderName + " joined the circle."
		case protocol.CircleChatTypes_LeaveCircle:
			message = row.SenderName + " left the circle."
		case protocol.CircleChatTypes_ChangedPosition:
			message = row.SenderName + "'s role was changed."
		default:
			message = ""
		}
	}
	mention := ""
	if row.MentionHashUserID != nil {
		mention = *row.MentionHashUserID
	}
	return &protocol.CircleChatResult{
		ChatId:                 row.ID,
		UserId:                 row.SenderHashUserID,
		Message:                message,
		StampId:                circleCloneInt64(row.StampMasterID),
		SendTime:               time.UnixMilli(row.SentAt).UTC(),
		ChatType:               protocol.CircleChatTypes(row.ChatType),
		UserName:               row.SenderName,
		MainMCharacterId:       circleCloneInt64(row.MainCharacterMasterID),
		DisplayAwakeningStatus: circleCloneBool(row.DisplayAwakeningStatus),
		MentionHashUserId:      mention,
		IconFrameMasterId:      row.IconFrameMasterID,
	}
}

func circleUTF16Length(value string) int {
	length := 0
	for _, character := range value {
		if character > 0xFFFF {
			length += 2
		} else {
			length++
		}
	}
	return length
}

func circleIsForeignKeyViolation(err error) bool {
	var pgError *pgconn.PgError
	return errors.As(err, &pgError) && pgError.Code == "23503"
}

func (h *CircleHub) trySendChatAsync(ctx *magicgonion.HubContext) (any, error) {
	var payload protocol.CircleChatPayload
	if err := ctx.DecodeArgs(&payload); err != nil {
		return nil, magicgonion.NewReturnStatusError(
			codes.InvalidArgument,
			fmt.Sprintf("invalid chat payload: %v", err),
		)
	}

	principal, groupName, err := h.requireJoined(ctx)
	if err != nil {
		return nil, err
	}
	circleID, err := h.resolveActiveCircleID(ctx.Context(), principal.AccountID)
	if err != nil {
		return nil, err
	}
	if circleID == nil {
		return &protocol.CircleChatSendResult{
			ErrorCode: protocol.CircleChatSendErrorCodes_NotFinishedJoin,
		}, nil
	}

	message := payload.Message
	if circleUTF16Length(message) > circleMaxMessageLength ||
		(message == "" && payload.StampId == nil) {
		return &protocol.CircleChatSendResult{
			ErrorCode: protocol.CircleChatSendErrorCodes_LongWordLength,
		}, nil
	}

	senderName := payload.UserName
	if strings.TrimSpace(senderName) == "" {
		senderName = principal.DisplayName
	}
	var mention *string
	if strings.TrimSpace(payload.MentionHashUserId) != "" {
		value := payload.MentionHashUserId
		mention = &value
	}
	mainCharacterID := payload.MainMCharacterId
	displayAwakening := payload.DisplayAwakeningStatus
	nowMs := realtimeNowUTC(h.svc).UnixMilli()
	row := circleChatRow{
		SenderHashUserID:       principal.HashUserID,
		Message:                message,
		StampMasterID:          circleCloneInt64(payload.StampId),
		ChatType:               int32(protocol.CircleChatTypes_Default),
		SenderName:             senderName,
		MainCharacterMasterID:  &mainCharacterID,
		DisplayAwakeningStatus: &displayAwakening,
		MentionHashUserID:      mention,
		IconFrameMasterID:      payload.IconFrameMasterId,
		SentAt:                 nowMs,
	}

	var inserted struct {
		ID int64 `gorm:"column:id"`
	}
	err = h.svc.DB.WithContext(ctx.Context()).Raw(`
		INSERT INTO realtime_circle_chats (
			circle_id, sender_account_id, sender_hash_user_id, message,
			stamp_master_id, chat_type, sender_name, main_character_master_id,
			display_awakening_status, mention_hash_user_id, icon_frame_master_id,
			sent_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING id
	`,
		*circleID,
		principal.AccountID,
		row.SenderHashUserID,
		row.Message,
		row.StampMasterID,
		row.ChatType,
		row.SenderName,
		mainCharacterID,
		displayAwakening,
		row.MentionHashUserID,
		row.IconFrameMasterID,
		row.SentAt,
		row.SentAt,
	).Scan(&inserted).Error
	if err != nil {
		if circleIsForeignKeyViolation(err) {
			return &protocol.CircleChatSendResult{
				ErrorCode: protocol.CircleChatSendErrorCodes_NotFinishedJoin,
			}, nil
		}
		return nil, err
	}

	row.ID = inserted.ID
	chat := row.toProtocol()
	if group := ctx.Groups.Get(groupName); group != nil {
		_ = group.Broadcast(protocol.ICircleHubReceiver_OnReceiveChat, chat)
	}
	return &protocol.CircleChatSendResult{
		ErrorCode: protocol.CircleChatSendErrorCodes_None,
	}, nil
}

func (h *CircleHub) getChatsAsync(ctx *magicgonion.HubContext) (any, error) {
	var lastCircleChatID *int64
	if err := ctx.DecodeArgs(&lastCircleChatID); err != nil {
		return nil, magicgonion.NewReturnStatusError(
			codes.InvalidArgument,
			fmt.Sprintf("invalid lastCircleChatsId: %v", err),
		)
	}

	principal, _, err := h.requireJoined(ctx)
	if err != nil {
		return nil, err
	}
	circleID, err := h.resolveActiveCircleID(ctx.Context(), principal.AccountID)
	if err != nil {
		return nil, err
	}
	if circleID == nil {
		return []*protocol.CircleChatResult{}, nil
	}

	afterChatID := int64(0)
	if lastCircleChatID != nil && *lastCircleChatID > 0 {
		afterChatID = *lastCircleChatID
	}
	var rows []circleChatRow
	err = h.svc.DB.WithContext(ctx.Context()).
		Table("realtime_circle_chats").
		Select(`
			id, sender_hash_user_id, message, stamp_master_id, chat_type,
			sender_name, main_character_master_id, display_awakening_status,
			mention_hash_user_id, icon_frame_master_id, sent_at
		`).
		Where(
			"circle_id = ? AND id > ? AND deleted_at IS NULL",
			*circleID,
			afterChatID,
		).
		Order("id ASC").
		Limit(circleMaxHistoryPageSize).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}

	result := make([]*protocol.CircleChatResult, 0, len(rows))
	for _, row := range rows {
		result = append(result, row.toProtocol())
	}
	return result, nil
}

func (h *CircleHub) latestCircleChatID(ctx context.Context, circleID int64) (int64, error) {
	var latest int64
	err := h.svc.DB.WithContext(ctx).
		Table("realtime_circle_chats").
		Select("COALESCE(MAX(id), 0)").
		Where("circle_id = ? AND deleted_at IS NULL", circleID).
		Scan(&latest).Error
	return latest, err
}

type circleReadStateRow struct {
	LastReadChatID int64 `gorm:"column:last_read_chat_id"`
}

func (h *CircleHub) getReadChatAsync(ctx *magicgonion.HubContext) (any, error) {
	principal, _, err := h.requireJoined(ctx)
	if err != nil {
		return nil, err
	}
	circleID, err := h.resolveActiveCircleID(ctx.Context(), principal.AccountID)
	if err != nil {
		return nil, err
	}
	if circleID == nil {
		return &protocol.CircleReadChat{}, nil
	}

	latestChatID, err := h.latestCircleChatID(ctx.Context(), *circleID)
	if err != nil {
		return nil, err
	}
	var state circleReadStateRow
	err = h.svc.DB.WithContext(ctx.Context()).
		Table("realtime_circle_chat_read_states").
		Select("last_read_chat_id").
		Where("circle_id = ? AND account_id = ?", *circleID, principal.AccountID).
		Limit(1).
		Scan(&state).Error
	if err != nil {
		return nil, err
	}
	lastReadChatID := state.LastReadChatID
	if lastReadChatID > latestChatID {
		lastReadChatID = latestChatID
	}
	return &protocol.CircleReadChat{
		LastReadChatId: lastReadChatID,
		LatestChatId:   latestChatID,
	}, nil
}

func (h *CircleHub) saveReadChatAsync(ctx *magicgonion.HubContext) (any, error) {
	var lastReadChatID int64
	if err := ctx.DecodeArgs(&lastReadChatID); err != nil {
		return nil, magicgonion.NewReturnStatusError(
			codes.InvalidArgument,
			fmt.Sprintf("invalid lastReadChatId: %v", err),
		)
	}

	principal, groupName, err := h.requireJoined(ctx)
	if err != nil {
		return nil, err
	}
	circleID, err := h.resolveActiveCircleID(ctx.Context(), principal.AccountID)
	if err != nil {
		return nil, err
	}
	if circleID == nil {
		read := &protocol.CircleReadChat{}
		circleBroadcastToSelf(
			ctx,
			groupName,
			protocol.ICircleHubReceiver_OnReceiveReadChat,
			read,
		)
		return nil, nil
	}

	latestChatID, err := h.latestCircleChatID(ctx.Context(), *circleID)
	if err != nil {
		return nil, err
	}
	normalized := lastReadChatID
	if normalized < 0 {
		normalized = 0
	}
	if normalized > latestChatID {
		normalized = latestChatID
	}

	var saved circleReadStateRow
	err = h.svc.DB.WithContext(ctx.Context()).Raw(`
		INSERT INTO realtime_circle_chat_read_states (
			circle_id, account_id, last_read_chat_id, updated_at
		) VALUES (?, ?, ?, ?)
		ON CONFLICT (circle_id, account_id) DO UPDATE SET
			last_read_chat_id = GREATEST(
				realtime_circle_chat_read_states.last_read_chat_id,
				EXCLUDED.last_read_chat_id
			),
			updated_at = CASE
				WHEN realtime_circle_chat_read_states.last_read_chat_id < EXCLUDED.last_read_chat_id
					THEN EXCLUDED.updated_at
				ELSE realtime_circle_chat_read_states.updated_at
			END
		RETURNING last_read_chat_id
	`,
		*circleID,
		principal.AccountID,
		normalized,
		realtimeNowUTC(h.svc).UnixMilli(),
	).Scan(&saved).Error
	if err != nil {
		return nil, err
	}

	savedRead := saved.LastReadChatID
	if savedRead > latestChatID {
		savedRead = latestChatID
	}
	read := &protocol.CircleReadChat{
		LastReadChatId: savedRead,
		LatestChatId:   latestChatID,
	}
	circleBroadcastToSelf(
		ctx,
		groupName,
		protocol.ICircleHubReceiver_OnReceiveReadChat,
		read,
	)
	return nil, nil
}

func (h *CircleHub) deleteChatAsync(ctx *magicgonion.HubContext) (any, error) {
	var chatID int64
	if err := ctx.DecodeArgs(&chatID); err != nil {
		return nil, magicgonion.NewReturnStatusError(
			codes.InvalidArgument,
			fmt.Sprintf("invalid chatId: %v", err),
		)
	}

	principal, groupName, err := h.requireJoined(ctx)
	if err != nil {
		return nil, err
	}
	circleID, err := h.resolveActiveCircleID(ctx.Context(), principal.AccountID)
	if err != nil {
		return nil, err
	}
	if circleID == nil {
		return nil, nil
	}

	nowMs := realtimeNowUTC(h.svc).UnixMilli()
	result := h.svc.DB.WithContext(ctx.Context()).Exec(`
		UPDATE realtime_circle_chats
		SET deleted_at = ?, deleted_by_account_id = ?
		WHERE id = ?
			AND circle_id = ?
			AND sender_account_id = ?
			AND deleted_at IS NULL
	`, nowMs, principal.AccountID, chatID, *circleID, principal.AccountID)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 1 {
		if group := ctx.Groups.Get(groupName); group != nil {
			_ = group.Broadcast(protocol.ICircleHubReceiver_OnDeleteChat, chatID)
		}
	}
	return nil, nil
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
