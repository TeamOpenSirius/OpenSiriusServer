package config

import (
	"fmt"
	"os"

	"github.com/goccy/go-yaml"
)

// Config holds the core open-source OpenSiriusServer configuration.
// Downstream deployments can embed this struct alongside their own proprietary fields.
type Config struct {
	Server     ServerConfig     `yaml:"server"`
	Database   DatabaseConfig   `yaml:"database"`
	MasterData MasterDataConfig `yaml:"masterdata"`
	Episodes   EpisodesConfig   `yaml:"episodes"`
	Log        LogConfig        `yaml:"log"`
}

type ServerConfig struct {
	HTTPAddr string `yaml:"http_addr"`
	GRPCAddr string `yaml:"grpc_addr"`
	Mode     string `yaml:"mode"` // "debug" or "release"
}

type DatabaseConfig struct {
	DSN string `yaml:"dsn"`
}

type MasterDataConfig struct {
	FilePath string `yaml:"file_path"`
	Version  string `yaml:"version"`
	URI      string `yaml:"uri"`
}

type EpisodesConfig struct {
	IndexPath string `yaml:"index_path"`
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
