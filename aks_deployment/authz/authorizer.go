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

	mu       sync.Mutex
	lastRead map[readKey]time.Time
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
func (a *AzureAuthorizer) logAccess(user string, target *authorization.CallTarget, allowed bool) {
	if allowed && api.GetMethodMetadata(target.APIName).Access == api.AccessReadOnly && !a.readDue(user, target.Namespace) {
		return
	}
	a.logger.Info("api access",
		tag.NewStringTag("user", user),
		tag.NewStringTag("api", target.APIName),
		tag.NewStringTag("namespace", target.Namespace),
		tag.NewBoolTag("allowed", allowed))

	if a.auditStore != nil {
		info, _ := a.userInfoCache.Load(user)
		a.auditStore.Record(AuditRecord{
			Email:     user,
			Name:      info.Name,
			OID:       info.OID,
			Roles:     info.Roles,
			API:       target.APIName,
			Namespace: target.Namespace,
			Allowed:   allowed,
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
