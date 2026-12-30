package circle

import (
	"context"
	"errors"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

/////////////////// Circle Authority ///////////////////

// ChangeCircleAuthority promotes, demotes, or transfers leadership.
func (c *Service) ChangeCircleAuthority(
	ctx context.Context,
	userID int64,
	payload protocol.CircleAuthorityChangePayload,
) (*protocol.CircleAuthorityResult, error) {
	circleIdentifier, circleOK := normalizeCircleIdentifier(payload.CircleHashedId, false)
	targetPublicID, targetErr := parsePublicUserID(payload.UserId)
	if userID <= 0 || !circleOK || targetErr != nil ||
		!isCircleAuthorityDefined(payload.Authority) ||
		payload.Authority == protocol.CircleAuthorities_None {
		return &protocol.CircleAuthorityResult{
			ResultStatus: protocol.CircleAuthorityResultStatus_DataNotFound,
		}, nil
	}
	nowMs := c.Clock.NowUTC().UnixMilli()
	var result *protocol.CircleAuthorityResult
	err := c.WithTx(ctx, func(tx *gorm.DB) error {
		actor, circle, err := c.loadCircleActor(ctx, tx, userID)
		if err != nil {
			return err
		}
		if actor == nil || circle == nil || !c.circleActorMatches(actor, circle, circleIdentifier) {
			result = &protocol.CircleAuthorityResult{
				ResultStatus: protocol.CircleAuthorityResultStatus_DataNotFound,
			}
			return nil
		}
		if actor.Role != int32(protocol.CircleAuthorities_Leader) {
			result = &protocol.CircleAuthorityResult{
				ResultStatus: protocol.CircleAuthorityResultStatus_PermissionDenied,
			}
			return nil
		}
		target, err := c.findActiveAccountByPublicID(ctx, tx, targetPublicID)
		if err != nil {
			return err
		}
		if target == nil || target.ID == userID {
			result = &protocol.CircleAuthorityResult{
				ResultStatus: protocol.CircleAuthorityResultStatus_DataNotFound,
			}
			return nil
		}
		var member circleMemberRecord
		err = tx.WithContext(ctx).
			Where("circle_id = ? AND user_id = ? AND is_active = ?", circle.ID, target.ID, true).
			Take(&member).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			result = &protocol.CircleAuthorityResult{
				ResultStatus: protocol.CircleAuthorityResultStatus_DataNotFound,
			}
			return nil
		}
		if err != nil {
			return err
		}
		desired := int32(payload.Authority)
		if desired == member.Role {
			result = &protocol.CircleAuthorityResult{
				ResultStatus: protocol.CircleAuthorityResultStatus_ChangeSuccess,
			}
			return nil
		}
		if desired == int32(protocol.CircleAuthorities_DeputyLeader) {
			var deputyCount int64
			if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
				Where("circle_id = ? AND is_active = ? AND role = ?",
					circle.ID, true, int32(protocol.CircleAuthorities_DeputyLeader)).
				Count(&deputyCount).Error; err != nil {
				return err
			}
			if deputyCount >= maxCircleDeputies {
				result = &protocol.CircleAuthorityResult{
					ResultStatus: protocol.CircleAuthorityResultStatus_DeputyLeaderFullJoin,
				}
				return nil
			}
		}
		if desired == int32(protocol.CircleAuthorities_Leader) {
			if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
				Where("circle_id = ? AND user_id = ?", circle.ID, userID).
				Updates(map[string]any{
					"role": int32(protocol.CircleAuthorities_DeputyLeader),
				}).Error; err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Model(&circleRecord{}).
				Where("id = ?", circle.ID).
				Updates(map[string]any{
					"owner_user_id": target.ID,
				}).Error; err != nil {
				return err
			}
		}
		if err := tx.WithContext(ctx).Model(&circleMemberRecord{}).
			Where("circle_id = ? AND user_id = ?", circle.ID, target.ID).
			Updates(map[string]any{
				"role":       desired,
				"updated_at": nowMs,
				"revision":   gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		status := protocol.CircleAuthorityResultStatus_ChangeSuccess
		if desired == int32(protocol.CircleAuthorities_Leader) {
			status = protocol.CircleAuthorityResultStatus_LeaderChangeSuccess
		}
		result = &protocol.CircleAuthorityResult{ResultStatus: status}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// isCircleAuthorityDefined reports whether circle authority defined.
func isCircleAuthorityDefined(value protocol.CircleAuthorities) bool {
	return value == protocol.CircleAuthorities_None ||
		value == protocol.CircleAuthorities_Member ||
		value == protocol.CircleAuthorities_DeputyLeader ||
		value == protocol.CircleAuthorities_Leader
}
