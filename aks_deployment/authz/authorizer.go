package main

import (
	"context"
	"sync"
	"time"

	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/server/common/api"
	"go.temporal.io/server/common/authorization"
	"go.temporal.io/server/common/log"
	"go.temporal.io/server/common/log/tag"
)

// readLogInterval limits how often allowed reads are logged per user and
// namespace, because the UI polls continuously.
const readLogInterval = 5 * time.Minute

// AzureAuthorizer behaves exactly like Temporal's default authorizer, except
// that read-only cluster-scoped APIs (ListNamespaces, GetClusterInfo,
// GetSearchAttributes, ...) are allowed for any caller holding a namespace
// role. The default authorizer requires a system role for them, which would
// stop a namespace-only user from loading the Temporal UI.
type AzureAuthorizer struct {
	delegate      authorization.Authorizer
	logger        log.Logger
	now           func() time.Time
	auditStore    *AuditStore
	userInfoCache *UserInfoCache

	mu           sync.Mutex
	lastRead     map[readKey]time.Time
	lastAuthTime map[string]int64
}

type readKey struct{ user, namespace string }

// NewAzureAuthorizer returns an authorizer that delegates to the default one
// and logs what token-authenticated users access.
func NewAzureAuthorizer(logger log.Logger, uic *UserInfoCache, store *AuditStore) authorization.Authorizer {
	return &AzureAuthorizer{
		delegate:      authorization.NewDefaultAuthorizer(),
		logger:        logger,
		now:           time.Now,
		auditStore:    store,
		userInfoCache: uic,
		lastRead:      make(map[readKey]time.Time),
		lastAuthTime:  make(map[string]int64),
	}
}

func (a *AzureAuthorizer) Authorize(ctx context.Context, claims *authorization.Claims, target *authorization.CallTarget) (authorization.Result, error) {
	result, err := a.decide(ctx, claims, target)
	if claims != nil && claims.AuthType == "jwt" {
		a.logAccess(claims.Subject, target, err == nil && result.Decision == authorization.DecisionAllow)
	}
	return result, err
}

// logAccess records every write and denial, and allowed reads once per interval.
// It also detects interactive logins by tracking the JWT auth_time claim.
func (a *AzureAuthorizer) logAccess(user string, target *authorization.CallTarget, allowed bool) {
	a.checkLogin(user)
	if allowed && api.GetMethodMetadata(target.APIName).Access == api.AccessReadOnly && !a.readDue(user, target.Namespace) {
		return
	}
	detail := extractRequestDetail(target.Request)
	a.logger.Info("api access",
		tag.NewStringTag("user", user),
		tag.NewStringTag("api", target.APIName),
		tag.NewStringTag("namespace", target.Namespace),
		tag.NewStringTag("workflow_id", detail.WorkflowID),
		tag.NewStringTag("run_id", detail.RunID),
		tag.NewStringTag("workflow_type", detail.WorkflowType),
		tag.NewBoolTag("allowed", allowed))

	if a.auditStore != nil {
		info, _ := a.userInfoCache.Load(user)
		a.auditStore.Record(AuditRecord{
			Email:        user,
			Name:         info.Name,
			OID:          info.OID,
			Roles:        info.Roles,
			API:          target.APIName,
			Namespace:    target.Namespace,
			WorkflowID:   detail.WorkflowID,
			RunID:        detail.RunID,
			WorkflowType: detail.WorkflowType,
			Allowed:      allowed,
		})
	}
}

// checkLogin detects interactive logins by comparing the JWT auth_time with
// the last value seen for this user. A change means the user re-authenticated.
func (a *AzureAuthorizer) checkLogin(user string) {
	info, ok := a.userInfoCache.Load(user)
	if !ok || info.AuthTime == 0 {
		return
	}
	a.mu.Lock()
	prev, seen := a.lastAuthTime[user]
	a.lastAuthTime[user] = info.AuthTime
	a.mu.Unlock()
	if seen && prev == info.AuthTime {
		return
	}
	a.logger.Info("user login",
		tag.NewStringTag("user", user),
		tag.NewInt64("auth_time", info.AuthTime))
	if a.auditStore != nil {
		a.auditStore.Record(AuditRecord{
			Email:   user,
			Name:    info.Name,
			OID:     info.OID,
			Roles:   info.Roles,
			API:     "UserLogin",
			Allowed: true,
		})
	}
}

func (a *AzureAuthorizer) readDue(user, namespace string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	key, now := readKey{user, namespace}, a.now()
	if last, ok := a.lastRead[key]; ok && now.Sub(last) < readLogInterval {
		return false
	}
	a.lastRead[key] = now
	return true
}

func (a *AzureAuthorizer) decide(ctx context.Context, claims *authorization.Claims, target *authorization.CallTarget) (authorization.Result, error) {
	m := api.GetMethodMetadata(target.APIName)
	if m.Scope == api.ScopeCluster && m.Access == api.AccessReadOnly && hasAnyNamespaceRole(claims) {
		return authorization.Result{
			Decision:  authorization.DecisionAllow,
			Principal: &commonpb.Principal{Type: claims.AuthType, Name: claims.Subject},
		}, nil
	}
	return a.delegate.Authorize(ctx, claims, target)
}

type workflowIDer interface {
	GetWorkflowId() string
}

type workflowExecutioner interface {
	GetWorkflowExecution() *commonpb.WorkflowExecution
}

type workflowTyper interface {
	GetWorkflowType() *commonpb.WorkflowType
}

type requestDetail struct {
	WorkflowID   string
	RunID        string
	WorkflowType string
}

func extractRequestDetail(req any) requestDetail {
	if req == nil {
		return requestDetail{}
	}
	var d requestDetail
	if w, ok := req.(workflowExecutioner); ok {
		if we := w.GetWorkflowExecution(); we != nil {
			d.WorkflowID = we.GetWorkflowId()
			d.RunID = we.GetRunId()
		}
	}
	if d.WorkflowID == "" {
		if w, ok := req.(workflowIDer); ok {
			d.WorkflowID = w.GetWorkflowId()
		}
	}
	if w, ok := req.(workflowTyper); ok {
		if wt := w.GetWorkflowType(); wt != nil {
			d.WorkflowType = wt.GetName()
		}
	}
	return d
}

func hasAnyNamespaceRole(claims *authorization.Claims) bool {
	if claims == nil {
		return false
	}
	for _, role := range claims.Namespaces {
		if role != authorization.RoleUndefined {
			return true
		}
	}
	return false
}
