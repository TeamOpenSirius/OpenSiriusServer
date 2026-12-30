package config

import (
	"fmt"
	"os"

	"github.com/goccy/go-yaml"
)

// Config holds the core open-source OpenSiriusServer configuration.
// Downstream deployments can embed this struct alongside their own proprietary fields.
type Config struct {
	Server        ServerConfig        `yaml:"server"`
	Database      DatabaseConfig      `yaml:"database"`
	Game          GameConfig          `yaml:"game"`
	Auth          AuthConfig          `yaml:"auth"`
	MasterData    MasterDataConfig    `yaml:"masterdata"`
	Episodes      EpisodesConfig      `yaml:"episodes"`
	Notifications NotificationsConfig `yaml:"notifications"`
	Log           LogConfig           `yaml:"log"`
}

// AuthConfig configures optional external JWT ticket authentication.
type AuthConfig struct {
	GameTicket GameTicketConfig `yaml:"game_ticket"`
}

// GameTicketConfig enables HS256 JWT login-ticket authentication on /api/Account/Authenticate.
type GameTicketConfig struct {
	Enabled    bool   `yaml:"enabled"`
	Prefix     string `yaml:"prefix"`
	Issuer     string `yaml:"issuer"`
	Audience   string `yaml:"audience"`
	SigningKey string `yaml:"signing_key"`
}

type ServerConfig struct {
	HTTPAddr string `yaml:"http_addr"`
	GRPCAddr string `yaml:"grpc_addr"`
	Mode     string `yaml:"mode"` // "debug" or "release"
}

type DatabaseConfig struct {
	DSN string `yaml:"dsn"`
}

// GameConfig controls public /api/Environment URLs, client version strings,
// registration gating, and maintenance status.
type GameConfig struct {
	ApplicationVersion     string `yaml:"application_version"`
	AssetVersion           string `yaml:"asset_version"`
	APIBaseURL             string `yaml:"api_base_url"`
	AssetBaseURL           string `yaml:"asset_base_url"`
	StaticContentURL       string `yaml:"static_content_url"`
	PhotoContentURL        string `yaml:"photo_content_url"`
	MasterDataURL          string `yaml:"master_data_url"`
	MultiRealTimeServerURL string `yaml:"multi_realtime_server_url"`
	ExternalPaymentURL     string `yaml:"external_payment_url"`
	RegistrationEnabled    *bool  `yaml:"registration_enabled"`
	IsMaintenance          bool   `yaml:"is_maintenance"`
	MaintenanceTitle       string `yaml:"maintenance_title"`
	MaintenanceMessage     string `yaml:"maintenance_message"`
}

// IsRegistrationEnabled reports whether direct client account registration is allowed.
// Defaults to true when unset.
func (g GameConfig) IsRegistrationEnabled() bool {
	if g.RegistrationEnabled == nil {
		return true
	}
	return *g.RegistrationEnabled
}

type MasterDataConfig struct {
	FilePath         string `yaml:"file_path"`
	ServeDir         string `yaml:"serve_dir"`
	Version          string `yaml:"version"`
	URI              string `yaml:"uri"`
	PublishTimestamp int64  `yaml:"publish_timestamp"`
}

type EpisodesConfig struct {
	IndexPath           string `yaml:"index_path"`
	IgnoreDisplayPeriod *bool  `yaml:"ignore_display_period"`
}

// IsIgnoreDisplayPeriod reports whether expired episode/story display periods should be allowed.
func (e EpisodesConfig) IsIgnoreDisplayPeriod() bool {
	if e.IgnoreDisplayPeriod == nil {
		return true
	}
	return *e.IgnoreDisplayPeriod
}

type NotificationsConfig struct {
	Directory         string `yaml:"directory"`
	DefaultBannerPath string `yaml:"default_banner_path"`
}

type LogConfig struct {
	Level  string `yaml:"level"`  // "debug", "info", "warn", "error"
	Format string `yaml:"format"` // "console" or "json"
}

// Default returns sensible local development defaults.
func Default() Config {
	return Config{
		Server: ServerConfig{
			HTTPAddr: ":8080",
			GRPCAddr: ":5000",
			Mode:     "debug",
		},
		Log: LogConfig{
			Level:  "info",
			Format: "console",
		},
	}
}

// LoadFile reads a YAML configuration file on top of Default().
func LoadFile(path string) (Config, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("read config %q: %w", path, err)
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse config %q: %w", path, err)
	}
	return cfg, nil
}
