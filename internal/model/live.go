package model

// LiveSession maps to live_sessions.
type LiveSession struct {
	ID           string  `gorm:"column:id;primaryKey"`
	UserID       int64   `gorm:"column:user_id;not null;index"`
	LiveMasterID int64   `gorm:"column:live_master_id;not null"`
	PartyID      int64   `gorm:"column:party_id;not null"`
	Mode         int32   `gorm:"column:mode;not null;default:0"`
	Status       int32   `gorm:"column:status;not null;default:0"`
	PayloadJSON  *string `gorm:"column:payload_json;type:jsonb"`
	StartedAt    int64   `gorm:"column:started_at;not null"`
	FinishedAt   *int64  `gorm:"column:finished_at"`
}

func (LiveSession) TableName() string { return "live_sessions" }

// LiveResult maps to live_results.
type LiveResult struct {
	ID           int64   `gorm:"column:id;primaryKey;autoIncrement"`
	UserID       int64   `gorm:"column:user_id;not null;index"`
	SessionID    *string `gorm:"column:session_id"`
	LiveMasterID int64   `gorm:"column:live_master_id;not null"`
	Score        int64   `gorm:"column:score;not null;default:0"`
	MaxCombo     int32   `gorm:"column:max_combo;not null;default:0"`
	ClearType    int32   `gorm:"column:clear_type;not null;default:0"`
	CreatedAt    int64   `gorm:"column:created_at;not null"`
}

func (LiveResult) TableName() string { return "live_results" }

// MusicState maps to music_states.
type MusicState struct {
	UserID        int64 `gorm:"column:user_id;primaryKey"`
	MusicMasterID int64 `gorm:"column:music_master_id;primaryKey"`
	IsUnlocked    bool  `gorm:"column:is_unlocked;not null;default:true"`
	IsBookmarked  bool  `gorm:"column:is_bookmarked;not null;default:false"`
	VocalVersion  int32 `gorm:"column:vocal_version;not null;default:0"`
	UpdatedAt     int64 `gorm:"column:updated_at;not null"`
}

func (MusicState) TableName() string { return "music_states" }

// MultiRoom maps to multi_rooms.
type MultiRoom struct {
	ID           string `gorm:"column:id;primaryKey"`
	HostUserID   int64  `gorm:"column:host_user_id;not null;index"`
	RoomType     int32  `gorm:"column:room_type;not null;default:0"`
	Status       int32  `gorm:"column:status;not null;default:0"`
	MaxMembers   int32  `gorm:"column:max_members;not null;default:4"`
	CreatedAt    int64  `gorm:"column:created_at;not null"`
	UpdatedAt    int64  `gorm:"column:updated_at;not null"`
}

func (MultiRoom) TableName() string { return "multi_rooms" }
