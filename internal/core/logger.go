package core

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/config"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

const maxLogLineChars = 512

func customTimeEncoder(t time.Time, enc zapcore.PrimitiveArrayEncoder) {
	enc.AppendString(t.Format("15:04:05 -0700"))
}

func customLevelEncoder(l zapcore.Level, enc zapcore.PrimitiveArrayEncoder) {
	var color string
	switch l {
	case zapcore.DebugLevel:
		color = "\033[36m[D]\033[0m"
	case zapcore.InfoLevel:
		color = "\033[32m[I]\033[0m"
	case zapcore.WarnLevel:
		color = "\033[33m[W]\033[0m"
	case zapcore.ErrorLevel:
		color = "\033[31m[E]\033[0m"
	case zapcore.FatalLevel:
		color = "\033[35m[F]\033[0m"
	default:
		color = fmt.Sprintf("%v", l)
	}
	enc.AppendString(color)
}

// truncatingCore caps message length so single log entries stay concise and readable.
type truncatingCore struct {
	zapcore.Core
	maxLen int
}

func (c *truncatingCore) With(fields []zapcore.Field) zapcore.Core {
	return &truncatingCore{Core: c.Core.With(fields), maxLen: c.maxLen}
}

func (c *truncatingCore) Check(ent zapcore.Entry, ce *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	if c.Enabled(ent.Level) {
		return ce.AddCore(ent, c)
	}
	return ce
}

func (c *truncatingCore) Write(ent zapcore.Entry, fields []zapcore.Field) error {
	if c.maxLen > 0 && len(ent.Message) > c.maxLen {
		ent.Message = ent.Message[:c.maxLen] + "...(truncated)"
	}
	for i := range fields {
		if fields[i].Type == zapcore.StringType && c.maxLen > 0 && len(fields[i].String) > c.maxLen {
			fields[i].String = fields[i].String[:c.maxLen] + "...(truncated)"
		}
	}
	return c.Core.Write(ent, fields)
}

// NewLogger constructs a unified zap.Logger matching the Sirius console format.
func NewLogger(cfg config.LogConfig) (*zap.Logger, error) {
	lvl := zapcore.InfoLevel
	if raw := strings.ToLower(strings.TrimSpace(cfg.Level)); raw != "" {
		if parsed, err := zapcore.ParseLevel(raw); err == nil {
			lvl = parsed
		}
	}

	if strings.EqualFold(cfg.Format, "json") {
		zcfg := zap.NewProductionConfig()
		zcfg.Level = zap.NewAtomicLevelAt(lvl)
		return zcfg.Build()
	}

	encCfg := zapcore.EncoderConfig{
		TimeKey:        "T",
		LevelKey:       "L",
		NameKey:        "N",
		CallerKey:      "",
		MessageKey:     "M",
		EncodeTime:     customTimeEncoder,
		EncodeLevel:    customLevelEncoder,
		EncodeName:     zapcore.FullNameEncoder,
		EncodeDuration: zapcore.SecondsDurationEncoder,
	}
	core := &truncatingCore{
		Core:   zapcore.NewCore(zapcore.NewConsoleEncoder(encCfg), zapcore.Lock(os.Stdout), lvl),
		maxLen: maxLogLineChars,
	}
	return zap.New(core).Named("sirius"), nil
}
