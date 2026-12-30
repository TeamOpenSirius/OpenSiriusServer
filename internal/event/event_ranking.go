package event

import (
	"context"
	"math"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
)

/////////////////// Event Master Validation ///////////////////

func emEventTypeDefined(eventType protocol.EventTypes) bool {
	switch eventType {
	case protocol.EventTypes_StoryEvent,
		protocol.EventTypes_SpecialEvent,
		protocol.EventTypes_CharacterBasePoint,
		protocol.EventTypes_AnotherNotation,
		protocol.EventTypes_CircleEvent,
		protocol.EventTypes_RouletteEvent,
		protocol.EventTypes_Concert,
		protocol.EventTypes_CourseMode,
		protocol.EventTypes_DugongRun,
		protocol.EventTypes_Trial,
		protocol.EventTypes_Concours:
		return true
	default:
		return false
	}
}

func (s *Service) eventRankingMaster(eventMasterID int64) (*protocol.EventMaster, error) {
	md := s.d.MasterData.Current()
	if md == nil || md.EventMaster == nil {
		return nil, emError(404, "event master not found", ErrEventMissionNotFound)
	}
	master, ok := md.EventMaster.Find(eventMasterID)
	if !ok || master.Id != eventMasterID || !emEventTypeDefined(master.EventType) {
		return nil, emError(404, "event master not found", ErrEventMissionNotFound)
	}
	return &master, nil
}

// ValidateEventRankingMaster mirrors EventRankingService.RequireEventType.
func (s *Service) ValidateEventRankingMaster(eventMasterID int64) error {
	_, err := s.eventRankingMaster(eventMasterID)
	return err
}

// ValidateStoryEventRankingMaster mirrors StoryEventRankingService's master lookup.
func (s *Service) ValidateStoryEventRankingMaster(eventMasterID int64) error {
	md := s.d.MasterData.Current()
	if md == nil || md.StoryEventMaster == nil {
		return emError(404, "story event master not found", ErrEventMissionNotFound)
	}
	if _, ok := md.StoryEventMaster.Find(eventMasterID); !ok {
		return emError(404, "story event master not found", ErrEventMissionNotFound)
	}
	return nil
}

// ValidateEventCampRankingMaster mirrors EventCampRankingService's master validation.
func (s *Service) ValidateEventCampRankingMaster(eventMasterID int64) error {
	md := s.d.MasterData.Current()
	if md == nil || md.EventMaster == nil {
		return emError(404, "event camp master not found", ErrEventMissionNotFound)
	}
	master, ok := md.EventMaster.Find(eventMasterID)
	if !ok || master.Id != eventMasterID || int32(master.EventType) != emEventTypeCamp {
		return emError(404, "event camp master not found", ErrEventMissionNotFound)
	}
	if md.EventCampMaster == nil {
		return emError(404, "event camp master not found", ErrEventMissionNotFound)
	}
	matches := 0
	for _, camp := range md.EventCampMaster.All() {
		if camp.EventMasterId == eventMasterID {
			matches++
			if camp.Id <= 0 {
				return emError(404, "event camp master not found", ErrEventMissionNotFound)
			}
		}
	}
	if matches != 1 {
		return emError(404, "event camp master not found", ErrEventMissionNotFound)
	}
	return nil
}

/////////////////// Event Ranking Queries ///////////////////

func (s *Service) topEventRanking(ctx context.Context, eventMasterID int64, eventType *int32) (*protocol.RawRankingResult, error) {
	out := &protocol.RawRankingResult{
		RawRanking:   []*protocol.RawRanking{},
		UserProfiles: []*protocol.SharedUserProfile{},
	}
	var rows []struct {
		UserID   int64 `gorm:"column:user_id"`
		PublicID int64 `gorm:"column:public_user_id"`
		Points   int64 `gorm:"column:points"`
	}
	q := `SELECT s.user_id, a.public_user_id, s.points
	      FROM event_user_states s
	      JOIN auth_accounts a ON a.id = s.user_id
	      JOIN user_profiles p ON p.user_id = s.user_id
	      WHERE s.event_master_id = ? AND s.points > 0`
	args := []any{eventMasterID}
	if eventType != nil {
		q += ` AND s.event_type = ?`
		args = append(args, *eventType)
	}
	q += ` ORDER BY s.points DESC, s.updated_at ASC, a.public_user_id ASC LIMIT 100`
	if err := s.d.DB.WithContext(ctx).Raw(q, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for i, r := range rows {
		uid := strconv.FormatInt(r.PublicID, 10)
		pt := r.Points
		if pt > math.MaxInt32 {
			pt = math.MaxInt32
		} else if pt < math.MinInt32 {
			pt = math.MinInt32
		}
		out.RawRanking = append(out.RawRanking, &protocol.RawRanking{
			Rank:   int32(i + 1),
			Point:  int32(pt),
			UserId: uid,
		})
		out.UserProfiles = append(out.UserProfiles, &protocol.SharedUserProfile{UserId: uid})
	}
	return out, nil
}

// TopEventRanking queries event_user_states for top point earners of an event.
func (s *Service) TopEventRanking(ctx context.Context, eventMasterID int64, eventType *int32) (*protocol.RawRankingResult, error) {
	master, err := s.eventRankingMaster(eventMasterID)
	if err != nil {
		return nil, err
	}
	if eventType == nil {
		value := int32(master.EventType)
		eventType = &value
	}
	return s.topEventRanking(ctx, eventMasterID, eventType)
}

// StoryEventTopRanking mirrors StoryEventRankingService.GetTopRankingAsync.
func (s *Service) StoryEventTopRanking(ctx context.Context, eventMasterID int64) (*protocol.RawRankingResult, error) {
	if err := s.ValidateStoryEventRankingMaster(eventMasterID); err != nil {
		return nil, err
	}
	eventType := emEventTypeStory
	return s.topEventRanking(ctx, eventMasterID, &eventType)
}

func (s *Service) myEventRanking(ctx context.Context, userID, eventMasterID int64, eventType *int32) (*protocol.RawRanking, error) {
	var rows []struct {
		Points int64 `gorm:"column:points"`
	}
	q := `SELECT points FROM event_user_states WHERE event_master_id = ? AND points > 0`
	args := []any{eventMasterID}
	if eventType != nil {
		q += ` AND event_type = ?`
		args = append(args, *eventType)
	}
	q += ` ORDER BY points DESC, updated_at ASC LIMIT 100`
	if err := s.d.DB.WithContext(ctx).Raw(q, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	var myPoints int64
	var found bool
	currentQuery := `SELECT COALESCE(points, 0) FROM event_user_states WHERE event_master_id = ? AND user_id = ?`
	currentArgs := []any{eventMasterID, userID}
	if eventType != nil {
		currentQuery += ` AND event_type = ?`
		currentArgs = append(currentArgs, *eventType)
	}
	currentQuery += ` LIMIT 1`
	if err := s.d.DB.WithContext(ctx).Raw(currentQuery, currentArgs...).Row().Scan(&myPoints); err == nil {
		found = true
	}
	if !found {
		return nil, nil
	}
	rank := int32(0)
	for i, r := range rows {
		if r.Points <= myPoints {
			rank = int32(i + 1)
			break
		}
	}
	return &protocol.RawRanking{Rank: rank, Point: int32(myPoints)}, nil
}

// MyEventRanking mirrors C# EventRankingService.GetMyRankingAsync.
func (s *Service) MyEventRanking(ctx context.Context, userID, eventMasterID int64) (*protocol.RawRanking, error) {
	master, err := s.eventRankingMaster(eventMasterID)
	if err != nil {
		return nil, err
	}
	eventType := int32(master.EventType)
	return s.myEventRanking(ctx, userID, eventMasterID, &eventType)
}

// MyStoryEventRanking mirrors StoryEventRankingService.GetMyRankingAsync.
func (s *Service) MyStoryEventRanking(ctx context.Context, userID, eventMasterID int64) (*protocol.RawRanking, error) {
	if err := s.ValidateStoryEventRankingMaster(eventMasterID); err != nil {
		return nil, err
	}
	eventType := emEventTypeStory
	ranking, err := s.myEventRanking(ctx, userID, eventMasterID, &eventType)
	if err != nil {
		return nil, err
	}
	if ranking == nil {
		return &protocol.RawRanking{}, nil
	}
	return ranking, nil
}
