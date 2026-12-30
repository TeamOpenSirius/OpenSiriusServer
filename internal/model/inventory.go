package model

// CharacterInstance maps to character_instances.
type CharacterInstance struct {
	ID                         int64  `gorm:"column:id;primaryKey;autoIncrement"`
	UserID                     int64  `gorm:"column:user_id;not null;index"`
	ProtocolObjectID           int64  `gorm:"column:protocol_object_id;not null;default:0"`
	CharacterMasterID          int64  `gorm:"column:character_master_id;not null"`
	Level                      int32  `gorm:"column:level;not null;default:1"`
	Experience                 int64  `gorm:"column:experience;not null;default:0"`
	Rank                       int32  `gorm:"column:rank;not null;default:0"`
	AwakeningLevel             int32  `gorm:"column:awakening_level;not null;default:0"`
	SenseLevel                 int32  `gorm:"column:sense_level;not null;default:1"`
	BloomLevel                 int32  `gorm:"column:bloom_level;not null;default:0"`
	AcquiredAt                 int64  `gorm:"column:acquired_at;not null"`
	UpdatedAt                  int64  `gorm:"column:updated_at;not null"`
	Revision                   int64  `gorm:"column:revision;not null;default:1"`
}

func (CharacterInstance) TableName() string { return "character_instances" }

// PosterInstance maps to poster_instances.
type PosterInstance struct {
	ID               int64 `gorm:"column:id;primaryKey;autoIncrement"`
	UserID           int64 `gorm:"column:user_id;not null;index"`
	ProtocolObjectID int64 `gorm:"column:protocol_object_id;not null;default:0"`
	PosterMasterID   int64 `gorm:"column:poster_master_id;not null"`
	Level            int32 `gorm:"column:level;not null;default:1"`
	Experience       int64 `gorm:"column:experience;not null;default:0"`
	ReleaseCount     int32 `gorm:"column:release_count;not null;default:0"`
	AcquiredAt       int64 `gorm:"column:acquired_at;not null"`
	UpdatedAt        int64 `gorm:"column:updated_at;not null"`
	Revision         int64 `gorm:"column:revision;not null;default:1"`
}

func (PosterInstance) TableName() string { return "poster_instances" }

// AccessoryInstance maps to accessory_instances.
type AccessoryInstance struct {
	ID                int64   `gorm:"column:id;primaryKey;autoIncrement"`
	UserID            int64   `gorm:"column:user_id;not null;index"`
	ProtocolObjectID  int64   `gorm:"column:protocol_object_id;not null;default:0"`
	AccessoryMasterID int64   `gorm:"column:accessory_master_id;not null"`
	Level             int32   `gorm:"column:level;not null;default:1"`
	Experience        int64   `gorm:"column:experience;not null;default:0"`
	IsLocked          bool    `gorm:"column:is_locked;not null;default:false"`
	EffectsJSON       *string `gorm:"column:effects_json;type:jsonb"`
	AcquiredAt        int64   `gorm:"column:acquired_at;not null"`
	UpdatedAt         int64   `gorm:"column:updated_at;not null"`
	Revision          int64   `gorm:"column:revision;not null;default:1"`
}

func (AccessoryInstance) TableName() string { return "accessory_instances" }

// CostumeInstance maps to costume_instances.
type CostumeInstance struct {
	ID              int64 `gorm:"column:id;primaryKey;autoIncrement"`
	UserID          int64 `gorm:"column:user_id;not null;index"`
	CostumeMasterID int64 `gorm:"column:costume_master_id;not null"`
	AcquiredAt      int64 `gorm:"column:acquired_at;not null"`
	UpdatedAt       int64 `gorm:"column:updated_at;not null"`
}

func (CostumeInstance) TableName() string { return "costume_instances" }

// AssetItemStack maps to asset_item_stacks.
type AssetItemStack struct {
	UserID       int64 `gorm:"column:user_id;primaryKey"`
	ItemMasterID int64 `gorm:"column:item_master_id;primaryKey"`
	Quantity     int64 `gorm:"column:quantity;not null;default:0"`
	UpdatedAt    int64 `gorm:"column:updated_at;not null"`
	Revision     int64 `gorm:"column:revision;not null;default:1"`
}

func (AssetItemStack) TableName() string { return "asset_item_stacks" }

// Party maps to parties.
type Party struct {
	ID               int64  `gorm:"column:id;primaryKey;autoIncrement"`
	UserID           int64  `gorm:"column:user_id;not null;index"`
	ProtocolObjectID int64  `gorm:"column:protocol_object_id;not null;default:0"`
	PartyIndex       int32  `gorm:"column:party_index;not null"`
	Name             string `gorm:"column:name;not null;default:''"`
	UpdatedAt        int64  `gorm:"column:updated_at;not null"`
	Revision         int64  `gorm:"column:revision;not null;default:1"`
}

func (Party) TableName() string { return "parties" }

// PartySlot maps to party_slots.
type PartySlot struct {
	ID                  int64  `gorm:"column:id;primaryKey;autoIncrement"`
	PartyID             int64  `gorm:"column:party_id;not null;index"`
	SlotIndex           int32  `gorm:"column:slot_index;not null"`
	CharacterInstanceID *int64 `gorm:"column:character_instance_id"`
	PosterInstanceID    *int64 `gorm:"column:poster_instance_id"`
	AccessoryInstanceID *int64 `gorm:"column:accessory_instance_id"`
	CostumeMasterID     *int64 `gorm:"column:costume_master_id"`
	UpdatedAt           int64  `gorm:"column:updated_at;not null"`
}

func (PartySlot) TableName() string { return "party_slots" }

// ProtocolDataObject maps to protocol_data_objects (generic persisted protocol objects).
type ProtocolDataObject struct {
	ID               int64  `gorm:"column:id;primaryKey;autoIncrement"`
	UserID           int64  `gorm:"column:user_id;not null;index"`
	ObjectType       string `gorm:"column:object_type;not null"`
	ObjectKey        string `gorm:"column:object_key;not null"`
	ProtocolObjectID int64  `gorm:"column:protocol_object_id;not null;default:0"`
	PayloadJSON      string `gorm:"column:payload_json;type:jsonb;not null"`
	UpdatedAt        int64  `gorm:"column:updated_at;not null"`
	Revision         int64  `gorm:"column:revision;not null;default:1"`
}

func (ProtocolDataObject) TableName() string { return "protocol_data_objects" }

// MailMessage maps to mail_messages.
type MailMessage struct {
	ID          int64  `gorm:"column:id;primaryKey;autoIncrement"`
	UserID      int64  `gorm:"column:user_id;not null;index"`
	Title       string `gorm:"column:title;not null"`
	Body        string `gorm:"column:body;not null"`
	IsReceived  bool   `gorm:"column:is_received;not null;default:false"`
	ExpiresAt   *int64 `gorm:"column:expires_at"`
	CreatedAt   int64  `gorm:"column:created_at;not null"`
	ReceivedAt  *int64 `gorm:"column:received_at"`
}

func (MailMessage) TableName() string { return "mail_messages" }
