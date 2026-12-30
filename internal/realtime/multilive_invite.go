package realtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"google.golang.org/grpc/codes"
	"strings"
	"time"
)

/////////////////// MultiLive Invitations And Member Decision ///////////////////

func (h *MultiLiveHub) notifyCircleMemberAsync(ctx *magicgonion.HubContext) (any, error) {
	principal, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}
	var (
		mainCharacterID        int64
		displayAwakeningStatus bool
		mIconFrameMasterID     int64
	)
	if err := ctx.DecodeArgs(&mainCharacterID, &displayAwakeningStatus, &mIconFrameMasterID); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid NotifyCircleMemberAsync args: %v", err))
	}

	h.mu.RLock()
	_, _, err = h.roomForMemberLocked(hallID, memberID)
	h.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	if principal.CircleID == nil || *principal.CircleID <= 0 {
		return nil, failedPrecondition("The MultiLive member does not belong to a circle.")
	}
	return nil, nil
}

func (h *MultiLiveHub) notifyFriendsAsync(ctx *magicgonion.HubContext) (any, error) {
	principal, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}
	var (
		friendUserIDs     []string
		mainCharacterID   int64
		displayAwakening  bool
		playerRank        int32
		trophyMasterID1   *int64
		trophyMasterID2   *int64
		trophyMasterID3   *int64
		iconFrameMasterID int64
	)
	if err := ctx.DecodeArgs(&friendUserIDs, &mainCharacterID, &displayAwakening, &playerRank, &trophyMasterID1, &trophyMasterID2, &trophyMasterID3, &iconFrameMasterID); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid NotifyFriendsAsync args: %v", err))
	}

	h.mu.RLock()
	room, _, err := h.roomForMemberLocked(hallID, memberID)
	if err == nil {
		err = requireOperation(room, multiLiveOperationNotifyFriends, "NotifyFriendsAsync")
	}
	roomHallID := ""
	roomHallType := protocol.MultiLiveHallType_None
	memberCount := 0
	if room != nil {
		roomHallID = room.hallID
		roomHallType = room.hallType
		memberCount = len(room.members)
	}
	h.mu.RUnlock()
	if err != nil {
		return nil, failedPrecondition(fmt.Sprintf("Friend invitations were rejected: %v.", err))
	}
	if !h.databaseAvailable() {
		return nil, failedPrecondition("Friend invitations were rejected: DatabaseUnavailable.")
	}
	sender, err := h.loadSenderProfile(ctx.Context(), principal.AccountID)
	if err != nil {
		return nil, failedPrecondition("Friend invitations were rejected: SenderProfileNotFound.")
	}
	if err := h.createFriendInvitations(ctx.Context(), sender, roomHallID, roomHallType, memberCount, friendUserIDs); err != nil {
		return nil, failedPrecondition(fmt.Sprintf("Friend invitations were rejected: %v.", err))
	}
	return nil, nil
}

/////////////////// Gameplay RPC Handlers ///////////////////

func (h *MultiLiveHub) readyForDecideMember(ctx *magicgonion.HubContext) (any, error) {
	_, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}

	var isReady bool
	if err := ctx.DecodeArgs(&isReady); err != nil {
		return nil, magicgonion.NewReturnStatusError(codes.InvalidArgument, fmt.Sprintf("invalid ReadyForDecideMember args: %v", err))
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, member, err := h.authorizeLocked(hallID, memberID, multiLiveOperationSetReadyForMemberDecision, false, "ReadyForDecideMember")
	if err != nil {
		return nil, err
	}

	member.user.IsReadyDecideMember = isReady
	h.touchRoomAndMember(room)
	expected := room.memberIDs()
	if isReady {
		room.arriveBarrier(multiLiveBarrierDecideMember, memberID, expected)
	} else {
		room.withdrawBarrier(multiLiveBarrierDecideMember, memberID)
	}
	if group := ctx.Groups.Get(roomGroupName(hallID)); group != nil {
		_ = group.BroadcastExceptSelf(
			ctx.Conn,
			protocol.IMultiLiveHubReceiver_OnReadyDecideMember,
			memberID,
			isReady,
		)
	}
	if !room.isPrivate {
		h.tryStartAutomaticLocked(room)
	}
	return nil, nil
}

func (h *MultiLiveHub) decideMemberAsync(ctx *magicgonion.HubContext) (any, error) {
	_, hallID, memberID, err := h.ensureRoom(ctx, true)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	room, _, err := h.authorizeLocked(hallID, memberID, multiLiveOperationDecideMembers, true, "DecideMemberAsync")
	if err != nil {
		return nil, err
	}
	if len(room.members) < multiLiveManualStartMinMem {
		return nil, failedPrecondition("DecideMemberAsync could not advance the MultiLive room: InsufficientMembers.")
	}
	expected := room.memberIDs()
	room.synchronizeBarrier(multiLiveBarrierDecideMember, expected)
	// MultiLiveRoomCoordinator: private manual start ignores readiness/barrier; public manual start checks them.
	if !room.isPrivate {
		if !room.allReady() || !room.barrierComplete(multiLiveBarrierDecideMember, expected) {
			return nil, failedPrecondition("DecideMemberAsync could not advance the MultiLive room: BarrierIncomplete.")
		}
	}
	if !room.transition(multiLivePhaseMusicSelecting) {
		return nil, failedPrecondition("DecideMemberAsync could not advance the MultiLive room: InvalidPhase.")
	}
	h.touchRoomAndMember(room)
	h.beginMusicSelectionLocked(room)
	return nil, nil
}

func (h *MultiLiveHub) activeMultiLiveRestriction(
	ctx context.Context,
	accountID int64,
) (time.Time, bool, error) {
	if !h.databaseAvailable() || accountID <= 0 {
		return time.Time{}, false, nil
	}
	nowMs := h.nowMillis()
	var restrictedUntil int64
	err := h.svc.DB.WithContext(ctx).
		Table("realtime_multi_live_restrictions").
		Select("restricted_until").
		Where("account_id = ? AND restricted_until > ?", accountID, nowMs).
		Order("restricted_until DESC").
		Limit(1).
		Row().Scan(&restrictedUntil)
	if err != nil {
		return time.Time{}, false, nil
	}
	return time.UnixMilli(restrictedUntil).UTC(), true, nil
}

func (h *MultiLiveHub) hasPendingInvitation(
	ctx context.Context,
	hallID string,
	accountID int64,
) (bool, error) {
	if !h.databaseAvailable() || accountID <= 0 {
		return false, nil
	}
	nowMs := h.nowMillis()
	var count int64
	err := h.svc.DB.WithContext(ctx).
		Table("realtime_multi_live_invitations").
		Where(
			"recipient_account_id = ? AND hall_id = ? AND status = ? AND expires_at > ?",
			accountID,
			hallID,
			multiLiveInvitationPending,
			nowMs,
		).
		Count(&count).Error
	return count > 0, err
}

func (h *MultiLiveHub) acceptPendingInvitationsForHall(
	ctx context.Context,
	hallID string,
	accountID int64,
) {
	if !h.databaseAvailable() || accountID <= 0 {
		return
	}
	nowMs := h.nowMillis()
	_ = h.svc.DB.WithContext(ctx).Exec(`
		UPDATE realtime_multi_live_invitations
		SET status = ?, handled_at = ?, updated_at = ?
		WHERE recipient_account_id = ? AND hall_id = ? AND status = ? AND expires_at > ?
	`, multiLiveInvitationAccepted, nowMs, nowMs, accountID, hallID, multiLiveInvitationPending, nowMs).Error
}

func (h *MultiLiveHub) cancelHostInvitationsForHall(
	ctx context.Context,
	hallID string,
	senderAccountID int64,
) {
	if !h.databaseAvailable() || senderAccountID <= 0 {
		return
	}
	nowMs := h.nowMillis()
	_ = h.svc.DB.WithContext(ctx).Exec(`
		UPDATE realtime_multi_live_invitations
		SET status = ?, handled_at = ?, updated_at = ?
		WHERE hall_id = ? AND sender_account_id = ? AND status = ?
	`, multiLiveInvitationCancelled, nowMs, nowMs, hallID, senderAccountID, multiLiveInvitationPending).Error
}

type multiLiveSenderProfile struct {
	AccountID              int64
	HashUserID             string
	DisplayName            string
	CharacterMasterID      int64
	DisplayAwakeningStatus bool
	PlayerRank             int32
	TrophyMasterID1        *int64
	TrophyMasterID2        *int64
	TrophyMasterID3        *int64
	IconFrameMasterID      int64
}

func (h *MultiLiveHub) loadSenderProfile(ctx context.Context, accountID int64) (*multiLiveSenderProfile, error) {
	var row struct {
		UserID                 int64  `gorm:"column:user_id"`
		HashUserID             string `gorm:"column:hash_user_id"`
		DisplayName            string `gorm:"column:display_name"`
		PlayerRank             int32  `gorm:"column:player_rank"`
		MainUCharacterID       int64  `gorm:"column:main_u_character_id"`
		TrophyMasterID1        *int64 `gorm:"column:trophy_master_id"`
		TrophyMasterID2        *int64 `gorm:"column:trophy_master_id_2"`
		TrophyMasterID3        *int64 `gorm:"column:trophy_master_id_3"`
		IconFrameMasterID      *int64 `gorm:"column:icon_frame_master_id"`
		CharacterMasterID      *int64 `gorm:"column:character_master_id"`
		DisplayAwakeningStatus *bool  `gorm:"column:display_awakening_status"`
	}
	err := h.svc.DB.WithContext(ctx).Raw(`
		SELECT p.user_id, p.hash_user_id, p.display_name, p.player_rank, p.main_u_character_id,
		       p.trophy_master_id, p.trophy_master_id_2, p.trophy_master_id_3, p.icon_frame_master_id,
		       c.character_master_id, c.display_awakening_status
		FROM user_profiles p
		LEFT JOIN character_instances c ON c.id = p.main_u_character_id AND c.user_id = p.user_id
		WHERE p.user_id = ?
	`, accountID).Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if row.UserID == 0 {
		return nil, fmt.Errorf("MultiLive sender profile not found")
	}
	profile := &multiLiveSenderProfile{
		AccountID:         row.UserID,
		HashUserID:        row.HashUserID,
		DisplayName:       row.DisplayName,
		PlayerRank:        row.PlayerRank,
		TrophyMasterID1:   row.TrophyMasterID1,
		TrophyMasterID2:   row.TrophyMasterID2,
		TrophyMasterID3:   row.TrophyMasterID3,
		IconFrameMasterID: 190001,
	}
	if row.CharacterMasterID != nil {
		profile.CharacterMasterID = *row.CharacterMasterID
	}
	if row.DisplayAwakeningStatus != nil {
		profile.DisplayAwakeningStatus = *row.DisplayAwakeningStatus
	}
	if row.IconFrameMasterID != nil {
		profile.IconFrameMasterID = *row.IconFrameMasterID
	}
	return profile, nil
}

func (h *MultiLiveHub) createFriendInvitations(
	ctx context.Context,
	sender *multiLiveSenderProfile,
	roomHallID string,
	roomHallType protocol.MultiLiveHallType,
	memberCount int,
	friendUserIDs []string,
) error {
	nowMs := h.nowMillis()
	expiresMs := nowMs + 120*1000
	multiLiveType := int32(protocol.MultiLiveTypes_Default)
	if roomHallType == protocol.MultiLiveHallType_TeamChallenge {
		multiLiveType = int32(protocol.MultiLiveTypes_TeamChallenge)
	}

	trimmed := make([]string, 0, len(friendUserIDs))
	seenIDs := make(map[string]struct{}, len(friendUserIDs))
	for _, raw := range friendUserIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, exists := seenIDs[id]; exists {
			continue
		}
		seenIDs[id] = struct{}{}
		trimmed = append(trimmed, id)
		if len(trimmed) >= 100 {
			break
		}
	}

	type recipientRow struct {
		AccountID    int64  `gorm:"column:account_id"`
		PublicUserID int64  `gorm:"column:public_user_id"`
		HashUserID   string `gorm:"column:hash_user_id"`
		DisplayName  string `gorm:"column:display_name"`
	}
	recipientsByAccount := make(map[int64]recipientRow)
	if len(trimmed) > 0 {
		var rows []recipientRow
		if err := h.svc.DB.WithContext(ctx).Raw(`
			SELECT a.id AS account_id, a.public_user_id, p.hash_user_id, p.display_name
			FROM social_friendships f
			JOIN auth_accounts a ON a.id = CASE
				WHEN f.lower_user_id = ? THEN f.higher_user_id
				ELSE f.lower_user_id
			END
			JOIN user_profiles p ON p.user_id = a.id
			WHERE (f.lower_user_id = ? OR f.higher_user_id = ?)
			  AND f.status = 2
			  AND (p.hash_user_id IN ? OR CAST(a.public_user_id AS TEXT) IN ?)
		`, sender.AccountID, sender.AccountID, sender.AccountID, trimmed, trimmed).Scan(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			recipientsByAccount[row.AccountID] = row
		}
	}

	for _, recipient := range recipientsByAccount {
		inviteIDBytes := make([]byte, 16)
		_, _ = rand.Read(inviteIDBytes)
		inviteID := "mli_" + hex.EncodeToString(inviteIDBytes)
		result := h.svc.DB.WithContext(ctx).Exec(`
			INSERT INTO realtime_multi_live_invitations (
				invite_id, recipient_account_id, sender_account_id, sender_hash_user_id,
				sender_name, character_master_id, display_awakening_status, player_rank,
				trophy_master_id_1, trophy_master_id_2, trophy_master_id_3,
				multi_live_type, hall_id, member_count_snapshot, icon_frame_master_id,
				status, invited_at, expires_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT DO NOTHING
		`,
			inviteID,
			recipient.AccountID,
			sender.AccountID,
			sender.HashUserID,
			sender.DisplayName,
			sender.CharacterMasterID,
			sender.DisplayAwakeningStatus,
			sender.PlayerRank,
			sender.TrophyMasterID1,
			sender.TrophyMasterID2,
			sender.TrophyMasterID3,
			multiLiveType,
			roomHallID,
			clampInt(memberCount, 0, 4),
			sender.IconFrameMasterID,
			multiLiveInvitationPending,
			nowMs,
			expiresMs,
			nowMs,
			nowMs,
		)
		if result.Error != nil {
			return result.Error
		}
	}
	return nil
}
