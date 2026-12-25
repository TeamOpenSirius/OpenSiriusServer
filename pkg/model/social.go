package model

// Circle maps to circles.
type Circle struct {
	ID          int64  `gorm:"column:id;primaryKey;autoIncrement"`
	Name        string `gorm:"column:name;not null"`
	Description string `gorm:"column:description;not null;default:''"`
	LeaderID    int64  `gorm:"column:leader_id;not null"`
	JoinPolicy  int32  `gorm:"column:join_policy;not null;default:0"`
	CreatedAt   int64  `gorm:"column:created_at;not null"`
	UpdatedAt   int64  `gorm:"column:updated_at;not null"`
}

func (Circle) TableName() string { return "circles" }

// CircleMember maps to circle_members.
type CircleMember struct {
	CircleID int64 `gorm:"column:circle_id;primaryKey"`
	UserID   int64 `gorm:"column:user_id;primaryKey"`
	Role     int32 `gorm:"column:role;not null;default:0"`
	JoinedAt int64 `gorm:"column:joined_at;not null"`
}

func (CircleMember) TableName() string { return "circle_members" }

// SocialFriendship maps to social_friendships.
type SocialFriendship struct {
	ID           int64 `gorm:"column:id;primaryKey;autoIncrement"`
	UserID       int64 `gorm:"column:user_id;not null;index"`
	TargetUserID int64 `gorm:"column:target_user_id;not null;index"`
	Status       int32 `gorm:"column:status;not null;default:0"`
	CreatedAt    int64 `gorm:"column:created_at;not null"`
	UpdatedAt    int64 `gorm:"column:updated_at;not null"`
}

func (SocialFriendship) TableName() string { return "social_friendships" }

// MissionProgress maps to mission_progress.
type MissionProgress struct {
	UserID          int64 `gorm:"column:user_id;primaryKey"`
	MissionMasterID int64 `gorm:"column:mission_master_id;primaryKey"`
	Progress        int64 `gorm:"column:progress;not null;default:0"`
	IsCleared       bool  `gorm:"column:is_cleared;not null;default:false"`
	IsReceived      bool  `gorm:"column:is_received;not null;default:false"`
	UpdatedAt       int64 `gorm:"column:updated_at;not null"`
}

func (MissionProgress) TableName() string { return "mission_progress" }

// Photo maps to photos.
type Photo struct {
	ID          int64  `gorm:"column:id;primaryKey;autoIncrement"`
	UserID      int64  `gorm:"column:user_id;not null;index"`
	StorageKey  string `gorm:"column:storage_key;not null"`
	MetadataJSON string `gorm:"column:metadata_json;type:jsonb;not null;default:'{}'"`
	CreatedAt   int64  `gorm:"column:created_at;not null"`
}

func (Photo) TableName() string { return "photos" }
