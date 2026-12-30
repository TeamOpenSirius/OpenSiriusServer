package model

// AuthAccount maps to auth_accounts.
type AuthAccount struct {
	ID           int64  `gorm:"column:id;primaryKey;autoIncrement"`
	UserKey      string `gorm:"column:user_key;uniqueIndex;not null"`
	AccountUUID  string `gorm:"column:account_uuid;type:uuid;uniqueIndex;not null"`
	PublicUserID int64  `gorm:"column:public_user_id;uniqueIndex;not null"`
	Status       int32  `gorm:"column:status;not null;default:0"`
	CreatedAt    int64  `gorm:"column:created_at;not null"`
	UpdatedAt    int64  `gorm:"column:updated_at;not null"`
	LastLoginAt  *int64 `gorm:"column:last_login_at"`
	Revision     int64  `gorm:"column:revision;not null;default:1"`
}

func (AuthAccount) TableName() string { return "auth_accounts" }

// AuthCredential maps to auth_credentials.
type AuthCredential struct {
	ID             int64   `gorm:"column:id;primaryKey;autoIncrement"`
	AccountID      int64   `gorm:"column:account_id;not null;index"`
	CredentialType int32   `gorm:"column:credential_type;not null"`
	Identifier     string  `gorm:"column:identifier;not null"`
	SecretHash     []byte  `gorm:"column:secret_hash"`
	SecretSalt     []byte  `gorm:"column:secret_salt"`
	MetadataJSON   *string `gorm:"column:metadata_json;type:jsonb"`
	CreatedAt      int64   `gorm:"column:created_at;not null"`
	UpdatedAt      int64   `gorm:"column:updated_at;not null"`
}

func (AuthCredential) TableName() string { return "auth_credentials" }

// AuthDevice maps to auth_devices.
type AuthDevice struct {
	ID               int64   `gorm:"column:id;primaryKey;autoIncrement"`
	AccountID        int64   `gorm:"column:account_id;not null"`
	DeviceIdentifier string  `gorm:"column:device_identifier;not null"`
	Platform         int32   `gorm:"column:platform;not null;default:0"`
	DeviceName       *string `gorm:"column:device_name"`
	AppVersion       *string `gorm:"column:app_version"`
	OSVersion        *string `gorm:"column:os_version"`
	FirstSeenAt      int64   `gorm:"column:first_seen_at;not null"`
	LastSeenAt       int64   `gorm:"column:last_seen_at;not null"`
	Trusted          bool    `gorm:"column:trusted;not null;default:false"`
}

func (AuthDevice) TableName() string { return "auth_devices" }

// AuthSession maps to auth_sessions.
type AuthSession struct {
	ID               string  `gorm:"column:id;primaryKey"`
	AccountID        int64   `gorm:"column:account_id;not null;index"`
	DeviceID         *int64  `gorm:"column:device_id"`
	AccessTokenHash  []byte  `gorm:"column:access_token_hash;uniqueIndex;not null"`
	RefreshTokenHash []byte  `gorm:"column:refresh_token_hash"`
	IssuedAt         int64   `gorm:"column:issued_at;not null"`
	ExpiresAt        int64   `gorm:"column:expires_at;not null"`
	RevokedAt        *int64  `gorm:"column:revoked_at"`
	LastUsedAt       *int64  `gorm:"column:last_used_at"`
	ClientVersion    *string `gorm:"column:client_version"`
	MetadataJSON     *string `gorm:"column:metadata_json;type:jsonb"`
}

func (AuthSession) TableName() string { return "auth_sessions" }
