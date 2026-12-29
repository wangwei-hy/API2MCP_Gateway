// v0.3 固定警示：无论 log_level 配置为何（包括 error），非回环监听与迁移默认
// 策略警示都必须写出（config-logging-v0.3.md §1、ADR-0028、FR-0301-13、
// FR-0307-10）。
//
// 实现方式：固定警示由本包独立的 writer 写出，不经过按级别过滤的 sink，因此
// 不存在被 log_level 抑制的路径。

package logging

import (
	"time"

	"github.com/api2mcp/gateway/internal/platform/config"
	"github.com/api2mcp/gateway/internal/platform/redact"
)

// warningEvent is the stable event name written for fixed warnings.
const warningEvent = "startup_warning"

// WarningSink writes fixed startup warnings. It is deliberately not
// level-filtered.
type WarningSink struct {
	w *JSONWriter
}

// NewWarningSink wraps w. A nil writer makes Emit a no-op error rather than a
// panic.
func NewWarningSink(w *JSONWriter) *WarningSink {
	return &WarningSink{w: w}
}

// EmittedWarning describes one warning record.
type EmittedWarning struct {
	// Identifier is the frozen warning marker (NON_LOOPBACK_AUTH_NO_TLS or
	// MIGRATION_DEFAULT_POLICY_REVIEW).
	Identifier string
	// Message is the fixed, untranslatable text.
	Message string
	// At is the emission time (UTC).
	At time.Time
}

// Emit writes one fixed warning line. The message is written verbatim (it is
// a fixed contract string) but still passes through redact.Error so a future
// wording slip cannot leak a credential.
func (s *WarningSink) Emit(w EmittedWarning) error {
	if s == nil || s.w == nil {
		return errNilWarningSink
	}
	at := w.At
	if at.IsZero() {
		at = time.Now().UTC()
	}
	return s.w.Write(map[string]any{
		"ts":         at.UTC().Format(time.RFC3339Nano),
		"level":      LevelWarn.String(),
		"event":      warningEvent,
		"warning":    w.Identifier,
		"message":    redact.Error(w.Message),
		"filterable": false,
	})
}

// EmitNonLoopback emits the fixed non-loopback / no-TLS warning when the
// listen address is non-loopback. It returns whether a record was written.
func (s *WarningSink) EmitNonLoopback(cfg *config.Config, at time.Time) (bool, error) {
	if cfg == nil || cfg.IsLoopbackListenAddress() {
		return false, nil
	}
	if err := s.Emit(EmittedWarning{
		Identifier: config.WarningNonLoopbackAuthNoTLS,
		Message:    config.NonLoopbackAuthNoTLSWarningText,
		At:         at,
	}); err != nil {
		return false, err
	}
	return true, nil
}

// EmitMigrationDefault emits the fixed migration-default-policy warning when a
// Tool still carries source=migration. It returns whether a record was written.
func (s *WarningSink) EmitMigrationDefault(migrationCount int, at time.Time) (bool, error) {
	if migrationCount <= 0 {
		return false, nil
	}
	if err := s.Emit(EmittedWarning{
		Identifier: config.WarningMigrationDefault,
		Message:    config.MigrationDefaultPolicyWarningText,
		At:         at,
	}); err != nil {
		return false, err
	}
	return true, nil
}

type warningSinkError string

func (e warningSinkError) Error() string { return string(e) }

const errNilWarningSink = warningSinkError("logging: nil warning sink")
