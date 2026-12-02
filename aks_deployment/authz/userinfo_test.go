package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUserInfoCacheStoreAndLoad(t *testing.T) {
	c := &UserInfoCache{}
	c.Store("alice@example.com", UserInfo{
		Email: "alice@example.com",
		Name:  "Alice",
		OID:   "oid-1",
		Roles: []string{"dev:writer"},
	})

	info, ok := c.Load("alice@example.com")
	require.True(t, ok)
	require.Equal(t, "Alice", info.Name)
	require.Equal(t, "oid-1", info.OID)
	require.Equal(t, []string{"dev:writer"}, info.Roles)

	_, ok = c.Load("bob@example.com")
	require.False(t, ok)
}

func TestUserInfoCacheOverwrite(t *testing.T) {
	c := &UserInfoCache{}
	c.Store("u", UserInfo{Name: "old"})
	c.Store("u", UserInfo{Name: "new"})
	info, _ := c.Load("u")
	require.Equal(t, "new", info.Name)
}
