package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	commonpb "go.temporal.io/api/common/v1"
	workflowservice "go.temporal.io/api/workflowservice/v1"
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

func callWithRequest(t *testing.T, a *AzureAuthorizer, claims *authorization.Claims, api, namespace string, req any) {
	t.Helper()
	_, _ = a.Authorize(context.Background(), claims, &authorization.CallTarget{APIName: api, Namespace: namespace, Request: req})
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

func TestLoginDetectedOnNewAuthTime(t *testing.T) {
	a, logs, _ := newObservedAuthorizer()
	user := jwtUser("a@example.com")

	// First call — no auth_time stored yet → no login logged.
	call(t, a, user, testStartWorkflowAPI, "dev")
	require.Equal(t, 1, logs.Len())
	require.Equal(t, "api access", logs.All()[0].Message)

	// Store auth_time and call again → first auth_time seen → login logged.
	a.userInfoCache.Store("a@example.com", UserInfo{Email: "a@example.com", AuthTime: 1000})
	call(t, a, user, testStartWorkflowAPI, "dev")
	require.Equal(t, 3, logs.Len())
	require.Equal(t, "user login", logs.All()[1].Message)
	require.Equal(t, "api access", logs.All()[2].Message)

	// Same auth_time again → no duplicate login.
	call(t, a, user, testStartWorkflowAPI, "dev")
	require.Equal(t, 4, logs.Len())
	require.Equal(t, "api access", logs.All()[3].Message)

	// New auth_time → new login.
	a.userInfoCache.Store("a@example.com", UserInfo{Email: "a@example.com", AuthTime: 2000})
	call(t, a, user, testStartWorkflowAPI, "dev")
	require.Equal(t, 6, logs.Len())
	require.Equal(t, "user login", logs.All()[4].Message)
	require.Equal(t, "api access", logs.All()[5].Message)
}

func TestExtractRequestDetail(t *testing.T) {
	t.Run("StartWorkflowExecution has workflow_id and type", func(t *testing.T) {
		req := &workflowservice.StartWorkflowExecutionRequest{
			WorkflowId:   "wf-123",
			WorkflowType: &commonpb.WorkflowType{Name: "MyWorkflow"},
		}
		d := extractRequestDetail(req)
		require.Equal(t, "wf-123", d.WorkflowID)
		require.Equal(t, "MyWorkflow", d.WorkflowType)
		require.Equal(t, "", d.RunID)
	})
	t.Run("SignalWorkflowExecution has execution with run_id", func(t *testing.T) {
		req := &workflowservice.SignalWorkflowExecutionRequest{
			WorkflowExecution: &commonpb.WorkflowExecution{WorkflowId: "wf-456", RunId: "run-abc"},
		}
		d := extractRequestDetail(req)
		require.Equal(t, "wf-456", d.WorkflowID)
		require.Equal(t, "run-abc", d.RunID)
	})
	t.Run("RequestCancelWorkflowExecution", func(t *testing.T) {
		req := &workflowservice.RequestCancelWorkflowExecutionRequest{
			WorkflowExecution: &commonpb.WorkflowExecution{WorkflowId: "wf-789", RunId: "run-xyz"},
		}
		d := extractRequestDetail(req)
		require.Equal(t, "wf-789", d.WorkflowID)
		require.Equal(t, "run-xyz", d.RunID)
	})
	t.Run("TerminateWorkflowExecution", func(t *testing.T) {
		req := &workflowservice.TerminateWorkflowExecutionRequest{
			WorkflowExecution: &commonpb.WorkflowExecution{WorkflowId: "wf-term"},
		}
		d := extractRequestDetail(req)
		require.Equal(t, "wf-term", d.WorkflowID)
	})
	t.Run("nil request", func(t *testing.T) {
		d := extractRequestDetail(nil)
		require.Equal(t, "", d.WorkflowID)
		require.Equal(t, "", d.RunID)
		require.Equal(t, "", d.WorkflowType)
	})
	t.Run("request without workflow ID", func(t *testing.T) {
		req := &workflowservice.ListWorkflowExecutionsRequest{}
		d := extractRequestDetail(req)
		require.Equal(t, "", d.WorkflowID)
	})
}

func TestAccessLogRecordsWorkflowDetail(t *testing.T) {
	a, logs, _ := newObservedAuthorizer()
	req := &workflowservice.SignalWorkflowExecutionRequest{
		WorkflowExecution: &commonpb.WorkflowExecution{WorkflowId: "my-workflow", RunId: "run-1"},
	}
	callWithRequest(t, a, jwtUser("a@example.com"),
		"/temporal.api.workflowservice.v1.WorkflowService/SignalWorkflowExecution", "dev", req)

	require.Equal(t, 1, logs.Len())
	fields := logs.All()[0].ContextMap()
	require.Equal(t, "my-workflow", fields["workflow_id"])
	require.Equal(t, "run-1", fields["run_id"])
}
