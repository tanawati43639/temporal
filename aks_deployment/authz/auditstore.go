package main

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "github.com/lib/pq"
	"go.temporal.io/server/common/log"
	"go.temporal.io/server/common/log/tag"
)

const (
	auditChannelSize = 4096
	createTableSQL   = `CREATE TABLE IF NOT EXISTS audit_access_log (
		id            BIGSERIAL    PRIMARY KEY,
		ts            TIMESTAMPTZ  NOT NULL DEFAULT now(),
		email         TEXT         NOT NULL,
		name          TEXT,
		oid           TEXT,
		roles         TEXT[],
		api           TEXT         NOT NULL,
		namespace     TEXT,
		workflow_id   TEXT,
		run_id        TEXT,
		workflow_type TEXT,
		allowed       BOOLEAN      NOT NULL
	)`
	addWorkflowIDCol    = `ALTER TABLE audit_access_log ADD COLUMN IF NOT EXISTS workflow_id TEXT`
	addRunIDCol         = `ALTER TABLE audit_access_log ADD COLUMN IF NOT EXISTS run_id TEXT`
	addWorkflowTypeCol  = `ALTER TABLE audit_access_log ADD COLUMN IF NOT EXISTS workflow_type TEXT`
	createIndexTSSQL    = `CREATE INDEX IF NOT EXISTS idx_audit_ts ON audit_access_log (ts)`
	createIndexEmailSQL = `CREATE INDEX IF NOT EXISTS idx_audit_email ON audit_access_log (email)`
	insertSQL           = `INSERT INTO audit_access_log (email, name, oid, roles, api, namespace, workflow_id, run_id, workflow_type, allowed) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`
)

// AuditRecord is what the authorizer sends to the store.
type AuditRecord struct {
	Email        string
	Name         string
	OID          string
	Roles        []string
	API          string
	Namespace    string
	WorkflowID   string
	RunID        string
	WorkflowType string
	Allowed      bool
}

// AuditStore writes audit records to Postgres in the background.
// If the channel is full or the DB is down, records are dropped — audit
// failures never block Temporal request handling.
type AuditStore struct {
	ch     chan AuditRecord
	db     *sql.DB
	logger log.Logger
}

// NewAuditStore opens a Postgres connection, ensures the table exists, and
// starts a background writer goroutine.
func NewAuditStore(dsn string, logger log.Logger) (*AuditStore, error) {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, fmt.Errorf("audit db open: %w", err)
	}
	db.SetMaxOpenConns(5)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(30 * time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("audit db ping: %w", err)
	}
	for _, ddl := range []string{createTableSQL, addWorkflowIDCol, addRunIDCol, addWorkflowTypeCol, createIndexTSSQL, createIndexEmailSQL} {
		if _, err := db.ExecContext(ctx, ddl); err != nil {
			db.Close()
			return nil, fmt.Errorf("audit schema init: %w", err)
		}
	}

	s := &AuditStore{ch: make(chan AuditRecord, auditChannelSize), db: db, logger: logger}
	go s.writer()
	return s, nil
}

// NewAuditStoreFromDB is for tests that supply their own *sql.DB.
func NewAuditStoreFromDB(db *sql.DB, logger log.Logger) *AuditStore {
	s := &AuditStore{ch: make(chan AuditRecord, auditChannelSize), db: db, logger: logger}
	go s.writer()
	return s
}

// Record enqueues an audit record. It never blocks: if the channel is full
// the record is dropped and a warning is logged.
func (s *AuditStore) Record(r AuditRecord) {
	select {
	case s.ch <- r:
	default:
		s.logger.Warn("audit channel full, dropping record",
			tag.NewStringTag("email", r.Email))
	}
}

// Close drains the channel and closes the DB.
func (s *AuditStore) Close() {
	close(s.ch)
}

func (s *AuditStore) writer() {
	for r := range s.ch {
		rolesArr := "{}"
		if len(r.Roles) > 0 {
			rolesArr = "{" + strings.Join(r.Roles, ",") + "}"
		}
		if _, err := s.db.Exec(insertSQL, r.Email, r.Name, r.OID, rolesArr, r.API, r.Namespace, r.WorkflowID, r.RunID, r.WorkflowType, r.Allowed); err != nil {
			s.logger.Warn("audit insert failed",
				tag.NewStringTag("email", r.Email), tag.Error(err))
		}
	}
	s.db.Close()
}

// BuildDSN constructs a Postgres DSN from the env vars Temporal already sets.
func BuildDSN(host, port, user, password, dbname, sslmode string) string {
	if sslmode == "" {
		sslmode = "disable"
	}
	return fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
		host, port, user, password, dbname, sslmode)
}
