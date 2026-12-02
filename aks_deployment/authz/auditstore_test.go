package main

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.temporal.io/server/common/log"
)

func noopLogger() log.Logger { return log.NewNoopLogger() }

func TestBuildDSN(t *testing.T) {
	dsn := BuildDSN("db.example.com", "5432", "u", "p", "mydb", "require")
	require.Contains(t, dsn, "host=db.example.com")
	require.Contains(t, dsn, "sslmode=require")
}

func TestBuildDSNDefaultSSL(t *testing.T) {
	dsn := BuildDSN("localhost", "5432", "u", "p", "mydb", "")
	require.Contains(t, dsn, "sslmode=disable")
}

func TestRecordDoesNotPanicOnFullChannel(t *testing.T) {
	s := &AuditStore{
		ch:     make(chan AuditRecord, 1),
		logger: noopLogger(),
	}
	s.Record(AuditRecord{Email: "a@x.com"})
	s.Record(AuditRecord{Email: "b@x.com"}) // channel full, should not panic
}
