package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.temporal.io/server/common/authorization"
	"go.temporal.io/server/common/log"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func newObservedAuthorizer() (*AzureAuthorizer, *observer.ObservedLogs, *time.Time) {
	core, logs := observer.New(zap.InfoLevel)
	a := NewAzureAuthorizer(log.NewZapLogger(zap.New(core)), &UserInfoCache{}, nil).(*AzureAuthorizer)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return now }
	return a, logs, &now
}

func call(t *testing.T, a *AzureAuthorizer, claims *authorization.Claims, api, namespace string) {
	t.Helper()
	_, err := a.Authorize(context.Background(), claims, &authorization.CallTarget{APIName: api, Namespace: namespace})
	require.NoError(t, err)
}

func jwtUser(name string) *authorization.Claims {
	return &authorization.Claims{AuthType: "jwt", Subject: name, Namespaces: map[string]authorization.Role{"dev": authorization.RoleWriter}}
}

func TestAccessLogRecordsUserAPINamespaceAndResult(t *testing.T) {
	a, logs, _ := newObservedAuthorizer()

	call(t, a, jwtUser("a@example.com"), testStartWorkflowAPI, "dev")

	require.Equal(t, 1, logs.Len())
	entry := logs.All()[0]
	require.Equal(t, "api access", entry.Message)
	fields := entry.ContextMap()
	require.Equal(t, "a@example.com", fields["user"])
	require.Equal(t, testStartWorkflowAPI, fields["api"])
	require.Equal(t, "dev", fields["namespace"])
	require.Equal(t, true, fields["allowed"])
}

func TestAccessLogRecordsEveryWriteAndDenial(t *testing.T) {
	a, logs, _ := newObservedAuthorizer()
	user := jwtUser("a@example.com")

	call(t, a, user, testStartWorkflowAPI, "dev")
	call(t, a, user, testStartWorkflowAPI, "dev")
	call(t, a, user, testDescribeNamespace, "prod")
	call(t, a, user, testDescribeNamespace, "prod")

	require.Equal(t, 4, logs.Len())
	require.Equal(t, false, logs.All()[3].ContextMap()["allowed"])
}

func TestAccessLogThrottlesAllowedReadsPerUserAndNamespace(t *testing.T) {
	a, logs, now := newObservedAuthorizer()

	call(t, a, jwtUser("a@example.com"), testDescribeNamespace, "dev")
	call(t, a, jwtUser("a@example.com"), testDescribeNamespace, "dev")
	require.Equal(t, 1, logs.Len())

	call(t, a, jwtUser("b@example.com"), testDescribeNamespace, "dev")
	call(t, a, jwtUser("a@example.com"), testListNamespaces, "")
	require.Equal(t, 3, logs.Len())

	*now = now.Add(readLogInterval)
	call(t, a, jwtUser("a@example.com"), testDescribeNamespace, "dev")
	require.Equal(t, 4, logs.Len())
}

func TestAccessLogSkipsNonUserCallers(t *testing.T) {
	a, logs, _ := newObservedAuthorizer()

	call(t, a, nil, testStartWorkflowAPI, "dev")
	call(t, a, &authorization.Claims{AuthType: "mtls", Subject: adminCertCommonName, System: authorization.RoleAdmin}, testStartWorkflowAPI, "dev")

	require.Zero(t, logs.Len())
}
