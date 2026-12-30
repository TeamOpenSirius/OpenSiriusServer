package userdata

import "github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"

/////////////////// MasterData Manifest ///////////////////

// BuildMasterDataManifest returns the configured MasterData manifest metadata.
func (s *Service) BuildMasterDataManifest() *protocol.MasterDataManifest {
	uri := "mastermemory.db"
	version := "1.0.0-oss"
	publishTS := s.d.Clock.NowUTC().UnixMilli()
	if s != nil && s.d != nil {
		if s.d.Config.MasterData.URI != "" {
			uri = s.d.Config.MasterData.URI
		}
		if s.d.Config.MasterData.Version != "" {
			version = s.d.Config.MasterData.Version
		}
		if s.d.Config.MasterData.PublishTimestamp > 0 {
			publishTS = s.d.Config.MasterData.PublishTimestamp
		}
	}
	return &protocol.MasterDataManifest{
		Uri:              uri,
		SasToken:         "",
		Version:          version,
		PublishTimestamp: publishTS,
	}
}

// BuildUserDataSnapshot builds the initial /api/data/user snapshot array for accountID.
