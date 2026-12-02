package main

import "sync"

// UserInfo holds identity fields extracted from the JWT that the authorizer
// needs for audit logging but authorization.Claims does not carry.
type UserInfo struct {
	Email    string
	Name     string
	OID      string
	Roles    []string
	AuthTime int64
}

// UserInfoCache is a thread-safe lookup from Subject (the Claims key) to the
// full user info the claim mapper extracted. The claim mapper writes; the
// authorizer reads.
type UserInfoCache struct {
	m sync.Map
}

func (c *UserInfoCache) Store(subject string, info UserInfo) {
	c.m.Store(subject, info)
}

func (c *UserInfoCache) Load(subject string) (UserInfo, bool) {
	v, ok := c.m.Load(subject)
	if !ok {
		return UserInfo{}, false
	}
	return v.(UserInfo), true
}
