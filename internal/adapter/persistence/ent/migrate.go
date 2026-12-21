// Package ent is the Ent persistence adapter boundary for API2MCP Gateway
// (ADR-0012). This file owns the idempotent migration entry point; it is the
// only persistence file owned by T-V02-03.
package ent

import (
	"context"
	"errors"
	"fmt"

	"entgo.io/ent/dialect/sql/schema"
	generated "github.com/api2mcp/gateway/ent"
)

var (
	// ErrNilClient is returned when Migrate is called without an Ent client.
	ErrNilClient = errors.New("ent migration: nil client")
	// ErrNilSchema is returned when the Ent client has no schema handle.
	ErrNilSchema = errors.New("ent migration: nil schema")
)

// Migrate applies the Ent schema to the configured PostgreSQL database.
//
// The operation is idempotent: Ent's Schema.Create creates missing tables,
// columns and indexes and leaves existing ones intact when called repeatedly.
// Destructive options (dropping columns or indexes) are explicitly disabled so
// a migration never deletes data (FR-0210-6/NFR-0210-4). Tables are created
// with foreign keys enabled.
//
// Any failure is returned as an explicit error so the composition root can
// fail fast at startup instead of continuing with degraded persistence
// (NFR-0210-3/AC-0210-6).
func Migrate(ctx context.Context, client *generated.Client) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if client == nil {
		return ErrNilClient
	}
	if client.Schema == nil {
		return ErrNilSchema
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("ent migration: %w", err)
	}

	opts := []schema.MigrateOption{
		schema.WithDropColumn(false),
		schema.WithDropIndex(false),
		schema.WithForeignKeys(true),
	}
	if err := client.Schema.Create(ctx, opts...); err != nil {
		return fmt.Errorf("ent migration failed: %w", err)
	}
	return nil
}

// MigrateIfEnabled runs Migrate only when migrateOnStart is true. It models
// the startup gate configured by migrate_on_start (config-v0.2.md §2): when
// disabled no database work happens; when enabled any failure is returned so
// the process fails fast.
func MigrateIfEnabled(ctx context.Context, migrateOnStart bool, client *generated.Client) error {
	if !migrateOnStart {
		return nil
	}
	return Migrate(ctx, client)
}
