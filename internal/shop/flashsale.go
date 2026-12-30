package shop

import (
	"context"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"gorm.io/gorm"
)

// MarkFlashSaleStagesRead persists completed and read flash sale stage state.
func (s *Service) MarkFlashSaleStagesRead(
	ctx context.Context,
	userID int64,
	stageIDs []int64,
) ([]protocol.IDataObjectUnion, error) {
	ids := make([]int64, 0, len(stageIDs))
	seen := make(map[int64]struct{}, len(stageIDs))
	for _, id := range stageIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	updates := make([]protocol.IDataObjectUnion, 0, len(ids))
	if len(ids) == 0 {
		return updates, nil
	}
	nowMs := s.nowUTC().UnixMilli()
	err := s.withTx(ctx, func(tx *gorm.DB) error {
		for _, id := range ids {
			if err := tx.WithContext(ctx).Exec(`
				INSERT INTO user_flash_sale_stage_states (
					user_id, flash_sale_stage_master_id, is_completed, read_at,
					revision, protocol_object_id, is_default
				) VALUES (?, ?, true, ?, 1, 0, false)
				ON CONFLICT (user_id, flash_sale_stage_master_id) DO UPDATE SET
					is_completed = true,
					read_at = EXCLUDED.read_at,
					revision = user_flash_sale_stage_states.revision + 1
			`, userID, id, nowMs).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		updates = append(updates, protocol.IDataObjectUnion{
			Key: 151,
			Value: &protocol.FlashSaleStage{
				Id:                     id,
				FlashSaleStageMasterId: id,
				PurchaseLimitedAt:      nil,
				IsDefault:              false,
				IsCompleted:            true,
			},
		})
	}
	return updates, nil
}
