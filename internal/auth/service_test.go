package auth_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/testutil"
)

func TestCreateUserAndLogin(t *testing.T) {
	svc := auth.NewService(testutil.MigratedSQLite(t), auth.Options{SessionIdleMinutes: 60, SessionAbsoluteDays: 7})
	ctx := context.Background()
	has, err := svc.HasUsers(ctx)
	if err != nil || has {
		t.Fatalf("HasUsers() = (%v, %v), want (false, nil)", has, err)
	}
	user, err := svc.CreateUser(ctx, auth.CreateUserInput{Username: "admin", Password: "adminadmin"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if user.Username != "admin" || user.Role != auth.RoleAdmin || user.AccessScope != auth.ScopeFull {
		t.Fatalf("unexpected user: %+v", user)
	}
	if _, err := svc.CreateUser(ctx, auth.CreateUserInput{Username: "admin", Password: "adminadmin"}); err == nil {
		t.Fatal("duplicate username accepted")
	} else if apiErr, ok := err.(*apierr.Error); !ok || apiErr.Code != "conflict" || apiErr.Status != 409 {
		t.Fatalf("duplicate error = %#v", err)
	}
	session, err := svc.Login(ctx, "admin", "adminadmin", auth.Meta{IP: "127.0.0.1"})
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if session.Token == "" || session.CSRFToken == "" {
		t.Fatalf("missing tokens: %+v", session)
	}
	if session.User.LastLoginAt != nil {
		t.Fatalf("createSession returned updated lastLoginAt = %v, want nil (pre-update row)", *session.User.LastLoginAt)
	}
	ctxAuth, err := svc.ValidateSession(ctx, session.Token)
	if err != nil || ctxAuth == nil {
		t.Fatalf("ValidateSession = (%+v, %v)", ctxAuth, err)
	}
	if ctxAuth.UserID != user.ID || ctxAuth.Via != "session" {
		t.Fatalf("unexpected context: %+v", ctxAuth)
	}
	csrf, err := svc.SessionCSRF(ctx, session.Token)
	if err != nil || csrf != session.CSRFToken {
		t.Fatalf("SessionCSRF = (%q, %v), want %q", csrf, err, session.CSRFToken)
	}
	if _, err := svc.Login(ctx, "admin", "wrong", auth.Meta{}); err == nil {
		t.Fatal("wrong password accepted")
	}
	if err := svc.Logout(ctx, session.Token); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if got, err := svc.ValidateSession(ctx, session.Token); err != nil || got != nil {
		t.Fatalf("ValidateSession after logout = (%+v, %v), want nil", got, err)
	}
}

func TestAPIKey(t *testing.T) {
	svc := auth.NewService(testutil.MigratedSQLite(t), auth.Options{})
	ctx := context.Background()
	user, err := svc.CreateUser(ctx, auth.CreateUserInput{Username: "admin", Password: "adminadmin", Role: auth.RoleAdmin})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	key, err := svc.CreateAPIKey(ctx, user.ID)
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	if !strings.HasPrefix(key, "why_") || len(key) != 36 {
		t.Fatalf("key = %q", key)
	}
	ctxAuth, err := svc.ValidateAPIKey(ctx, key)
	if err != nil || ctxAuth == nil || ctxAuth.Via != "apiKey" || ctxAuth.Role != auth.RoleAdmin {
		t.Fatalf("ValidateAPIKey = (%+v, %v)", ctxAuth, err)
	}
	if got, err := svc.ValidateAPIKey(ctx, key+"x"); err != nil || got != nil {
		t.Fatalf("ValidateAPIKey(wrong) = (%+v, %v), want nil", got, err)
	}
	if err := svc.RevokeAPIKey(ctx, user.ID); err != nil {
		t.Fatalf("RevokeAPIKey: %v", err)
	}
	if got, err := svc.ValidateAPIKey(ctx, key); err != nil || got != nil {
		t.Fatalf("ValidateAPIKey after revoke = (%+v, %v), want nil", got, err)
	}
}

func TestInvites(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	svc := auth.NewService(raw, auth.Options{SessionIdleMinutes: 60, SessionAbsoluteDays: 7})
	ctx := context.Background()
	admin, err := svc.CreateUser(ctx, auth.CreateUserInput{Username: "admin", Password: "adminadmin", Role: auth.RoleAdmin})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	user, err := svc.CreateInactiveUser(ctx, auth.CreateInactiveUserInput{SuggestedUsername: "Alice Example", Role: auth.RoleUser, AccessScope: auth.ScopeLimited})
	if err != nil {
		t.Fatalf("CreateInactiveUser: %v", err)
	}
	if !user.Disabled || user.Username != "AliceExample" {
		t.Fatalf("unexpected inactive user: %+v", user)
	}
	invite, err := svc.CreateInvite(ctx, user.ID, admin.ID, 7)
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	info, err := svc.InviteInfo(ctx, invite.Token)
	if err != nil || !info.Valid || info.SuggestedUsername != "AliceExample" {
		t.Fatalf("InviteInfo = (%+v, %v)", info, err)
	}
	users, err := svc.ListUsers(ctx)
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	if len(users) != 2 || !users[1].InvitePending {
		t.Fatalf("ListUsers = %+v", users)
	}
	session, err := svc.AcceptInvite(ctx, invite.Token, "alice", "supersecret", auth.Meta{})
	if err != nil {
		t.Fatalf("AcceptInvite: %v", err)
	}
	if session.User.Username != "alice" || session.User.Disabled || session.User.Role != auth.RoleUser || session.User.AccessScope != auth.ScopeLimited {
		t.Fatalf("accepted user = %+v", session.User)
	}
	info, err = svc.InviteInfo(ctx, invite.Token)
	if err != nil || info.Valid {
		t.Fatalf("InviteInfo after use = (%+v, %v), want invalid", info, err)
	}
	if _, err := svc.AcceptInvite(ctx, invite.Token, "other", "supersecret", auth.Meta{}); err == nil || !strings.Contains(err.Error(), "invalid or has expired") {
		t.Fatalf("reused invite error = %v", err)
	}
	updated, err := svc.ListUsers(ctx)
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	for _, u := range updated {
		if u.ID == user.ID && u.InvitePending {
			t.Fatal("accepted user still has invitePending")
		}
	}
}

func TestDeleteUserCleansMappings(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	svc := auth.NewService(raw, auth.Options{})
	ctx := context.Background()
	admin, err := svc.CreateUser(ctx, auth.CreateUserInput{Username: "admin", Password: "adminadmin", Role: auth.RoleAdmin})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	user, err := svc.CreateInactiveUser(ctx, auth.CreateInactiveUserInput{SuggestedUsername: "dave"})
	if err != nil {
		t.Fatalf("CreateInactiveUser: %v", err)
	}
	if _, err := raw.Exec(ctx, `INSERT INTO user_media_identities (id, user_id, connection_id, provider, provider_user_id, username, created_at) VALUES (?, ?, 'c1', 'emby', 'u1', 'dave', ?)`, "identity-1", user.ID, 1); err != nil {
		t.Fatalf("insert identity: %v", err)
	}
	if _, err := raw.Exec(ctx, `INSERT INTO media_server_connections (id, provider, name, url, user_map_json, created_at) VALUES ('c1', 'emby', 'Emby', 'http://emby', ?, ?)`, `{"dave":"`+user.ID+`","keep":"`+admin.ID+`"}`, 1); err != nil {
		t.Fatalf("insert connection: %v", err)
	}
	if err := svc.DeleteUser(ctx, admin.ID, user.ID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	var mapping string
	if err := raw.QueryRow(ctx, `SELECT user_map_json FROM media_server_connections WHERE id = 'c1'`).Scan(&mapping); err != nil {
		t.Fatalf("read mapping: %v", err)
	}
	if strings.Contains(mapping, user.ID) || !strings.Contains(mapping, admin.ID) {
		t.Fatalf("mapping = %s", mapping)
	}
	if err := svc.DeleteUser(ctx, admin.ID, admin.ID); err == nil {
		t.Fatal("self delete allowed")
	} else if apiErr, ok := err.(*apierr.Error); !ok || apiErr.Code != "self_delete" {
		t.Fatalf("self delete error = %#v", err)
	}
	if err := svc.DeleteUser(ctx, admin.ID, "missing"); err == nil {
		t.Fatal("delete missing user allowed")
	} else if apiErr, ok := err.(*apierr.Error); !ok || apiErr.Code != "not_found" {
		t.Fatalf("missing delete error = %#v", err)
	}
	var errorsAs *apierr.Error
	if !errors.As(apierr.NotFound("User"), &errorsAs) {
		t.Fatal("errors.As failed")
	}
}
