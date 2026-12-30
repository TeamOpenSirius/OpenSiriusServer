package model

// RealtimePresenceConnection maps to realtime_presence_connections.
type RealtimePresenceConnection struct {
	ConnectionID string `gorm:"column:connection_id;primaryKey"`
	AccountID    int64  `gorm:"column:account_id;not null;index"`
	HubKind      int32  `gorm:"column:hub_kind;not null"`
	ConnectedAt  int64  `gorm:"column:connected_at;not null"`
	ExpiresAt    int64  `gorm:"column:expires_at;not null"`
}

func (RealtimePresenceConnection) TableName() string { return "realtime_presence_connections" }

// RealtimeCircleChat maps to realtime_circle_chats.
type RealtimeCircleChat struct {
	ID        int64  `gorm:"column:id;primaryKey;autoIncrement"`
	CircleID  int64  `gorm:"column:circle_id;not null;index"`
	UserID    int64  `gorm:"column:user_id;not null"`
	ChatType  int32  `gorm:"column:chat_type;not null;default:0"`
	Message   string `gorm:"column:message;not null;default:''"`
	StampID   *int64 `gorm:"column:stamp_id"`
	IsDeleted bool   `gorm:"column:is_deleted;not null;default:false"`
	CreatedAt int64  `gorm:"column:created_at;not null"`
}

func (RealtimeCircleChat) TableName() string { return "realtime_circle_chats" }
