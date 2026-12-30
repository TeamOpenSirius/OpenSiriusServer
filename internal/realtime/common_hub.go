package realtime

import (
	"context"
	"errors"
	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/model"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"gorm.io/gorm"
	"strings"
	"sync"
	"time"
)

/////////////////// Common Hub Authentication And Presence ///////////////////

const (
	commonGroupName          = "common"
	connKeyCommonJoined      = "common:joined"
	connKeyCommonPrincipal   = "common:principal"
	realtimeHubKindCommon    = int32(1)
	realtimeHubKindCircle    = int32(2)
	realtimePresenceLease    = 60 * time.Second
	realtimeLastUsedInterval = 60 * time.Second
)

type realtimeSessionPrincipal struct {
	AccountID    int64
	PublicUserID int64
	HashUserID   string
	DisplayName  string
	CircleID     *int64
	SessionID    string
}

// CommonHub implements MagicOnion ICommonHub over MagicGonion.
type CommonHub struct {
	svc *deps.Deps
	hub *magicgonion.HubBuilder

	mu      sync.RWMutex
	members map[string]struct{}
}

// NewCommonHub constructs and registers all ICommonHub methods from internal/protocol.
func NewCommonHub(svc *deps.Deps) *CommonHub {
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

func realtimeNowUTC(svc *deps.Deps) time.Time {
	if svc != nil && svc.Clock != nil {
		return svc.Clock.NowUTC().UTC()
	}
	return time.Now().UTC()
}

func realtimeBearerToken(headers metadata.MD) string {
	values := headers.Get("authorization")
	if len(values) == 0 {
		return ""
	}
	const prefix = "Bearer "
	value := values[0]
	if len(value) < len(prefix) || !strings.EqualFold(value[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(value[len(prefix):])
}

func authenticateRealtime(
	ctx context.Context,
	svc *deps.Deps,
	headers metadata.MD,
	previous *realtimeSessionPrincipal,
) (*realtimeSessionPrincipal, error) {
	token := realtimeBearerToken(headers)
	if token == "" {
		return nil, magicgonion.NewReturnStatusError(
			codes.Unauthenticated,
			"Authorization metadata is missing.",
		)
	}
	if svc == nil || svc.DB == nil {
		return nil, magicgonion.NewReturnStatusError(
			codes.Unavailable,
			"Realtime authentication service is unavailable.",
		)
	}

	now := realtimeNowUTC(svc)
	nowMs := now.UnixMilli()
	db := svc.DB.WithContext(ctx)

	var session model.AuthSession
	err := db.Where("access_token_hash = ?", auth.HashToken(token)).Take(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, magicgonion.NewReturnStatusError(
			codes.Unauthenticated,
			"The session is invalid or expired.",
		)
	}
	if err != nil {
		return nil, magicgonion.NewReturnStatusError(
			codes.Unavailable,
			"Realtime authentication service is unavailable.",
		)
	}
	if session.RevokedAt != nil || session.ExpiresAt <= nowMs {
		if previous != nil &&
			previous.AccountID == session.AccountID &&
			previous.SessionID == session.ID &&
			session.RevokedAt != nil {
			return nil, magicgonion.NewReturnStatusError(
				codes.Unauthenticated,
				"The account session has been revoked.",
			)
		}
		return nil, magicgonion.NewReturnStatusError(
			codes.Unauthenticated,
			"The session is invalid or expired.",
		)
	}

	var fenced bool
	err = db.Raw("SELECT net_game_is_fenced(?)", session.AccountID).Scan(&fenced).Error
	if err != nil {
		return nil, magicgonion.NewReturnStatusError(
			codes.Unavailable,
			"Realtime authentication service is unavailable.",
		)
	}
	if fenced {
		return nil, magicgonion.NewReturnStatusError(
			codes.Unauthenticated,
			"The session is invalid or expired.",
		)
	}

	var account model.AuthAccount
	err = db.Where("id = ? AND status = 0", session.AccountID).Take(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, magicgonion.NewReturnStatusError(
			codes.Unauthenticated,
			"The session is invalid or expired.",
		)
	}
	if err != nil {
		return nil, magicgonion.NewReturnStatusError(
			codes.Unavailable,
			"Realtime authentication service is unavailable.",
		)
	}

	var profile model.UserProfile
	err = db.Where("user_id = ?", session.AccountID).Take(&profile).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, magicgonion.NewReturnStatusError(
			codes.Unauthenticated,
			"The session is invalid or expired.",
		)
	}
	if err != nil {
		return nil, magicgonion.NewReturnStatusError(
			codes.Unavailable,
			"Realtime authentication service is unavailable.",
		)
	}

	var activeCircleID int64
	err = db.Table("circle_members AS m").
		Select("m.circle_id").
		Joins("JOIN circles AS c ON c.id = m.circle_id").
		Where("m.user_id = ? AND m.is_active = ? AND c.is_active = ?", session.AccountID, true, true).
		Order("m.circle_id ASC").
		Limit(1).
		Scan(&activeCircleID).Error
	if err != nil {
		return nil, magicgonion.NewReturnStatusError(
			codes.Unavailable,
			"Realtime authentication service is unavailable.",
		)
	}

	var circleID *int64
	if activeCircleID > 0 {
		value := activeCircleID
		circleID = &value
	} else if profile.CircleID != nil {
		value := *profile.CircleID
		circleID = &value
	}

	cutoff := now.Add(-realtimeLastUsedInterval).UnixMilli()
	err = db.Model(&model.AuthSession{}).
		Where("id = ? AND (last_used_at IS NULL OR last_used_at < ?)", session.ID, cutoff).
		Update("last_used_at", nowMs).Error
	if err != nil {
		return nil, magicgonion.NewReturnStatusError(
			codes.Unavailable,
			"Realtime authentication service is unavailable.",
		)
	}

	return &realtimeSessionPrincipal{
		AccountID:    account.ID,
		PublicUserID: account.PublicUserID,
		HashUserID:   profile.HashUserID,
		DisplayName:  profile.DisplayName,
		CircleID:     circleID,
		SessionID:    session.ID,
	}, nil
}

func registerRealtimePresence(
	ctx context.Context,
	svc *deps.Deps,
	connectionID string,
	accountID int64,
	hubKind int32,
) error {
	if svc == nil || svc.DB == nil {
		return errors.New("realtime database unavailable")
	}
	nowMs := realtimeNowUTC(svc).UnixMilli()
	expiresAt := nowMs + realtimePresenceLease.Milliseconds()
	return svc.DB.WithContext(ctx).Exec(`
		INSERT INTO realtime_presence_connections (
			connection_id, account_id, hub, connected_at, last_seen_at, expires_at
		) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (connection_id) DO UPDATE SET
			account_id = EXCLUDED.account_id,
			hub = EXCLUDED.hub,
			connected_at = EXCLUDED.connected_at,
			last_seen_at = EXCLUDED.last_seen_at,
			expires_at = EXCLUDED.expires_at
	`, connectionID, accountID, hubKind, nowMs, nowMs, expiresAt).Error
}

func cleanupRealtimePresence(svc *deps.Deps, connectionID string, accountID int64) error {
	if svc == nil || svc.DB == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db := svc.DB.WithContext(ctx)
	if err := db.Exec(
		"DELETE FROM realtime_presence_connections WHERE connection_id = ?",
		connectionID,
	).Error; err != nil {
		return err
	}
	if accountID <= 0 {
		return nil
	}
	nowMs := realtimeNowUTC(svc).UnixMilli()
	return db.Exec(`
		UPDATE auth_accounts
		SET last_login_at = CASE
				WHEN last_login_at IS NULL OR last_login_at < ? THEN ?
				ELSE last_login_at
			END,
			updated_at = ?,
			revision = revision + 1
		WHERE id = ?
	`, nowMs, nowMs, nowMs, accountID).Error
}

func (h *CommonHub) onDisconnected(conn *magicgonion.Connection) {
	h.mu.Lock()
	delete(h.members, conn.ContextID())
	h.mu.Unlock()

	rawPrincipal, ok := conn.GetItem(connKeyCommonPrincipal)
	if !ok {
		return
	}
	principal, _ := rawPrincipal.(*realtimeSessionPrincipal)
	if principal == nil {
		return
	}
	if err := cleanupRealtimePresence(h.svc, conn.ContextID(), principal.AccountID); err != nil &&
		h.svc != nil && h.svc.Logger != nil {
		h.svc.Logger.Error("CommonHub disconnect cleanup failed",
			zap.String("connection_id", conn.ContextID()),
			zap.Error(err))
	}
}

func (h *CommonHub) requireJoined(ctx *magicgonion.HubContext) (*realtimeSessionPrincipal, error) {
	joinedValue, ok := ctx.Conn.GetItem(connKeyCommonJoined)
	if !ok {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"CommonHub.JoinAsync must be called first.",
		)
	}
	joined, _ := joinedValue.(bool)
	principalValue, principalOK := ctx.Conn.GetItem(connKeyCommonPrincipal)
	stored, _ := principalValue.(*realtimeSessionPrincipal)
	if !joined || !principalOK || stored == nil {
		return nil, magicgonion.NewReturnStatusError(
			codes.FailedPrecondition,
			"CommonHub.JoinAsync must be called first.",
		)
	}

	current, err := authenticateRealtime(ctx.Context(), h.svc, ctx.Conn.Headers(), stored)
	if err != nil {
		return nil, err
	}
	if current.AccountID != stored.AccountID || current.SessionID != stored.SessionID {
		return nil, magicgonion.NewReturnStatusError(
			codes.Unauthenticated,
			"The realtime connection no longer matches the active session.",
		)
	}
	ctx.Conn.SetItem(connKeyCommonPrincipal, current)
	return current, nil
}

func (h *CommonHub) joinAsync(ctx *magicgonion.HubContext) (any, error) {
	if value, ok := ctx.Conn.GetItem(connKeyCommonJoined); ok {
		if joined, _ := value.(bool); joined {
			if _, err := h.requireJoined(ctx); err != nil {
				return nil, err
			}
			if group := ctx.Groups.Get(commonGroupName); group != nil {
				_ = group.BroadcastToSelf(ctx.Conn, protocol.ICommonHubReceiver_OnJoin)
			} else {
				_ = ctx.Conn.Push(protocol.ICommonHubReceiver_OnJoin)
			}
			return nil, nil
		}
	}

	principal, err := authenticateRealtime(ctx.Context(), h.svc, ctx.Conn.Headers(), nil)
	if err != nil {
		return nil, err
	}

	group := ctx.Groups.Add(commonGroupName, ctx.Conn)
	ctx.Conn.SetItem(connKeyCommonPrincipal, principal)
	if err := registerRealtimePresence(
		ctx.Context(),
		h.svc,
		ctx.Conn.ContextID(),
		principal.AccountID,
		realtimeHubKindCommon,
	); err != nil {
		return nil, err
	}
	ctx.Conn.SetItem(connKeyCommonJoined, true)

	h.mu.Lock()
	h.members[ctx.Conn.ContextID()] = struct{}{}
	h.mu.Unlock()

	if h.svc != nil && h.svc.Logger != nil {
		h.svc.Logger.Info("CommonHub joined",
			zap.String("connection_id", ctx.Conn.ContextID()),
			zap.Int64("account_id", principal.AccountID))
	}

	_ = group.BroadcastToSelf(ctx.Conn, protocol.ICommonHubReceiver_OnJoin)
	return nil, nil
}

type commonMultiLiveInvitationRow struct {
	InviteID               string `gorm:"column:invite_id"`
	SenderName             string `gorm:"column:sender_name"`
	CharacterMasterID      int64  `gorm:"column:character_master_id"`
	DisplayAwakeningStatus bool   `gorm:"column:display_awakening_status"`
	PlayerRank             int32  `gorm:"column:player_rank"`
	TrophyMasterID1        *int64 `gorm:"column:trophy_master_id_1"`
	TrophyMasterID2        *int64 `gorm:"column:trophy_master_id_2"`
	TrophyMasterID3        *int64 `gorm:"column:trophy_master_id_3"`
	MultiLiveType          int32  `gorm:"column:multi_live_type"`
	HallID                 string `gorm:"column:hall_id"`
	MemberCountSnapshot    int32  `gorm:"column:member_count_snapshot"`
	InvitedAt              int64  `gorm:"column:invited_at"`
	IconFrameMasterID      int64  `gorm:"column:icon_frame_master_id"`
}

func (h *CommonHub) getMultiLiveInvitationsFromFriendAsync(ctx *magicgonion.HubContext) (any, error) {
	principal, err := h.requireJoined(ctx)
	if err != nil {
		return nil, err
	}
	if h.svc == nil || h.svc.DB == nil {
		return nil, errors.New("realtime database unavailable")
	}

	nowMs := realtimeNowUTC(h.svc).UnixMilli()
	db := h.svc.DB.WithContext(ctx.Context())
	if err := db.Exec(`
		UPDATE realtime_multi_live_invitations
		SET status = ?, handled_at = ?, updated_at = ?
		WHERE recipient_account_id = ? AND status = ? AND expires_at <= ?
	`, int32(4), nowMs, nowMs, principal.AccountID, int32(0), nowMs).Error; err != nil {
		return nil, err
	}

	var rows []commonMultiLiveInvitationRow
	if err := db.Table("realtime_multi_live_invitations").
		Select(`
			invite_id, sender_name, character_master_id, display_awakening_status,
			player_rank, trophy_master_id_1, trophy_master_id_2, trophy_master_id_3,
			multi_live_type, hall_id, member_count_snapshot, invited_at, icon_frame_master_id
		`).
		Where(
			"recipient_account_id = ? AND status = ? AND expires_at > ?",
			principal.AccountID,
			int32(0),
			nowMs,
		).
		Order("invited_at DESC").
		Limit(100).
		Find(&rows).Error; err != nil {
		return nil, err
	}

	result := make([]*protocol.MultiLiveInvitation, 0, len(rows))
	for _, row := range rows {
		result = append(result, &protocol.MultiLiveInvitation{
			InviteId:               row.InviteID,
			UserName:               row.SenderName,
			CharacterMasterId:      row.CharacterMasterID,
			DisplayAwakeningStatus: row.DisplayAwakeningStatus,
			PlayerRank:             row.PlayerRank,
			TrophyMasterId1:        row.TrophyMasterID1,
			TrophyMasterId2:        row.TrophyMasterID2,
			TrophyMasterId3:        row.TrophyMasterID3,
			MultiLiveType:          protocol.MultiLiveTypes(row.MultiLiveType),
			HallId:                 row.HallID,
			MemberCount:            row.MemberCountSnapshot,
			InvitedAt:              time.UnixMilli(row.InvitedAt).UTC(),
			IconFrameMasterId:      row.IconFrameMasterID,
		})
	}
	return result, nil
}
