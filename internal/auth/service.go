// Package auth ports the Node AuthService: users, password login, sessions,
// CSRF tokens, API keys, invites, OIDC identity links, RBAC and audit logs.
package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"

	"golang.org/x/text/unicode/norm"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/security/password"
)

// Role is a user role.
type Role string

// AccessScope controls which areas a non-admin account can use.
type AccessScope string

// Supported roles.
const (
	RoleAdmin    Role = "admin"
	RoleUser     Role = "user"
	RoleReadonly Role = "readonly"
)

// Supported access scopes.
const (
	ScopeFull     AccessScope = "full"
	ScopeLimited  AccessScope = "limited"
	ScopeRequests AccessScope = "requests"
)

var roleRank = map[Role]int{RoleReadonly: 1, RoleUser: 2, RoleAdmin: 3}

// User is the API representation of a user row.
type User struct {
	ID                 string      `json:"id"`
	Username           string      `json:"username"`
	Role               Role        `json:"role"`
	AccessScope        AccessScope `json:"accessScope"`
	RequestAutoApprove bool        `json:"requestAutoApprove"`
	RequestAutoMonitor bool        `json:"requestAutoMonitor"`
	RequestAutoSearch  bool        `json:"requestAutoSearch"`
	CreatedAt          int64       `json:"createdAt"`
	LastLoginAt        *int64      `json:"lastLoginAt"`
	Disabled           bool        `json:"disabled"`
	APIKeyPrefix       *string     `json:"apiKeyPrefix"`
	InvitePending      bool        `json:"invitePending"`
	InviteExpiresAt    *int64      `json:"inviteExpiresAt"`
}

// AuthContext identifies the authenticated caller.
type AuthContext struct {
	UserID      string      `json:"userId"`
	Username    string      `json:"username"`
	Role        Role        `json:"role"`
	AccessScope AccessScope `json:"accessScope"`
	Via         string      `json:"via"`
}

// Session is the result of a login or invite acceptance.
type Session struct {
	Token     string
	CSRFToken string
	User      User
}

// Options configures the auth service.
type Options struct {
	SessionIdleMinutes  int
	SessionAbsoluteDays int
	DisableAuth         bool
	Logger              *slog.Logger
	Now                 func() time.Time
}

// Service implements authentication and account management.
type Service struct {
	db          *db.Raw
	idleMinutes int
	absDays     int
	disableAuth bool
	logger      *slog.Logger
	now         func() time.Time
}

// NewService creates an auth service.
func NewService(raw *db.Raw, opts Options) *Service {
	if opts.SessionIdleMinutes <= 0 {
		opts.SessionIdleMinutes = 60 * 24 * 7
	}
	if opts.SessionAbsoluteDays <= 0 {
		opts.SessionAbsoluteDays = 30
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Service{
		db:          raw,
		idleMinutes: opts.SessionIdleMinutes,
		absDays:     opts.SessionAbsoluteDays,
		disableAuth: opts.DisableAuth,
		logger:      opts.Logger,
		now:         opts.Now,
	}
}

func (s *Service) nowMillis() int64 { return s.now().UnixMilli() }

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{3,64}$`)

func jsLength(value string) int { return len(utf16.Encode([]rune(value))) }

func validUsername(username string) bool { return usernamePattern.MatchString(username) }

// HasUsers reports whether any user account exists.
func (s *Service) HasUsers(ctx context.Context) (bool, error) {
	var n int64
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*) AS n FROM users`).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// CreateUserInput is the input for CreateUser.
type CreateUserInput struct {
	Username    string
	Password    string
	Role        Role
	AccessScope AccessScope
}

// CreateUser creates an active account.
func (s *Service) CreateUser(ctx context.Context, input CreateUserInput) (User, error) {
	username := strings.TrimSpace(input.Username)
	if !validUsername(username) {
		return User{}, apierr.New("invalid_username", "Username must be 3–64 characters (letters, digits, . _ -)", http.StatusBadRequest, nil)
	}
	if jsLength(input.Password) < 8 {
		return User{}, apierr.New("weak_password", "Password must be at least 8 characters", http.StatusBadRequest, nil)
	}
	var existingID string
	err := s.db.QueryRow(ctx, `SELECT id FROM users WHERE username = ?`, username).Scan(&existingID)
	if err == nil {
		return User{}, apierr.New("conflict", fmt.Sprintf(`User "%s" already exists`, username), http.StatusConflict, nil)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return User{}, err
	}
	role := input.Role
	if role == "" {
		role = RoleAdmin
	}
	scope := input.AccessScope
	if scope == "" {
		if role == RoleAdmin {
			scope = ScopeFull
		} else {
			scope = ScopeLimited
		}
	}
	id := ids.NewULID()
	now := s.nowMillis()
	hash, err := password.Hash(input.Password)
	if err != nil {
		return User{}, err
	}
	if _, err := s.db.Exec(ctx,
		`INSERT INTO users (id, username, password_hash, role, created_at, disabled, access_scope) VALUES (?, ?, ?, ?, ?, 0, ?)`,
		id, username, hash, string(role), now, string(scope),
	); err != nil {
		return User{}, err
	}
	return User{
		ID:                 id,
		Username:           username,
		Role:               role,
		AccessScope:        scope,
		RequestAutoApprove: false,
		RequestAutoMonitor: true,
		RequestAutoSearch:  true,
		CreatedAt:          now,
		LastLoginAt:        nil,
		Disabled:           false,
		APIKeyPrefix:       nil,
	}, nil
}

// CreateInactiveUserInput is the input for CreateInactiveUser.
type CreateInactiveUserInput struct {
	SuggestedUsername  string
	Role               Role
	AccessScope        AccessScope
	RequestAutoApprove *bool
	RequestAutoMonitor *bool
	RequestAutoSearch  *bool
}

// CreateInactiveUser creates a disabled account intended to be activated by an
// invite link.
func (s *Service) CreateInactiveUser(ctx context.Context, input CreateInactiveUserInput) (User, error) {
	cleaned := norm.NFKD.String(input.SuggestedUsername)
	var b strings.Builder
	for _, r := range cleaned {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
			b.WriteRune(r)
		}
	}
	cleaned = strings.Trim(b.String(), "-_.")
	if len(cleaned) > 48 {
		cleaned = cleaned[:48]
	}
	base := cleaned
	if len(base) < 3 {
		raw := ids.Token(3)
		var filtered strings.Builder
		for _, r := range raw {
			if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				filtered.WriteRune(r)
			}
		}
		randPart := filtered.String()
		if len(randPart) > 4 {
			randPart = randPart[:4]
		}
		if randPart == "" {
			randPart = "new"
		}
		base = "user-" + randPart
	}
	username := base
	for i := 2; ; i++ {
		var existingID string
		err := s.db.QueryRow(ctx, `SELECT id FROM users WHERE username = ?`, username).Scan(&existingID)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return User{}, err
		}
		suffix := fmt.Sprintf("-%d", i)
		cut := 64 - len(suffix)
		if cut > len(base) {
			cut = len(base)
		}
		username = base[:cut] + suffix
	}
	id := ids.NewULID()
	now := s.nowMillis()
	hash, err := password.Hash(ids.Token(24))
	if err != nil {
		return User{}, err
	}
	role := input.Role
	if role == "" {
		role = RoleUser
	}
	scope := input.AccessScope
	if scope == "" {
		if role == RoleAdmin {
			scope = ScopeFull
		} else {
			scope = ScopeLimited
		}
	}
	autoMonitor := 1
	if input.RequestAutoMonitor != nil && !*input.RequestAutoMonitor {
		autoMonitor = 0
	}
	autoSearch := 1
	if input.RequestAutoSearch != nil && !*input.RequestAutoSearch {
		autoSearch = 0
	}
	autoApprove := 0
	if input.RequestAutoApprove != nil && *input.RequestAutoApprove {
		autoApprove = 1
	}
	if _, err := s.db.Exec(ctx,
		`INSERT INTO users (id, username, password_hash, role, created_at, disabled, access_scope, request_auto_approve, request_auto_monitor, request_auto_search)
		 VALUES (?, ?, ?, ?, ?, 1, ?, ?, ?, ?)`,
		id, username, hash, string(role), now, string(scope), autoApprove, autoMonitor, autoSearch,
	); err != nil {
		return User{}, err
	}
	row, err := s.getUserRow(ctx, id)
	if err != nil {
		return User{}, err
	}
	return s.toUser(row), nil
}

// Invite is a newly created invite link.
type Invite struct {
	Token     string `json:"token"`
	ExpiresAt int64  `json:"expiresAt"`
}

// CreateInvite creates or replaces a user's invite link.
func (s *Service) CreateInvite(ctx context.Context, userID, createdBy string, ttlDays int) (Invite, error) {
	var existing string
	err := s.db.QueryRow(ctx, `SELECT id FROM users WHERE id = ?`, userID).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		return Invite{}, apierr.NotFound("User")
	}
	if err != nil {
		return Invite{}, err
	}
	now := s.nowMillis()
	if _, err := s.db.Exec(ctx, `UPDATE user_invites SET used_at = ? WHERE user_id = ? AND used_at IS NULL`, now, userID); err != nil {
		return Invite{}, err
	}
	rawToken := ids.Token(32)
	if ttlDays == 0 {
		ttlDays = 7
	}
	if ttlDays < 1 {
		ttlDays = 1
	}
	if ttlDays > 30 {
		ttlDays = 30
	}
	expiresAt := now + int64(ttlDays)*86_400_000
	if _, err := s.db.Exec(ctx,
		`INSERT INTO user_invites (id, user_id, token_hash, expires_at, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		ids.NewULID(), userID, ids.SHA256Hex(rawToken), expiresAt, createdBy, now,
	); err != nil {
		return Invite{}, err
	}
	s.audit(ctx, createdBy, "user.invite.created", userID, map[string]any{"expiresAt": expiresAt}, "")
	return Invite{Token: rawToken, ExpiresAt: expiresAt}, nil
}

// InviteInfo describes an invite token without consuming it.
type InviteInfo struct {
	Valid             bool   `json:"valid"`
	SuggestedUsername string `json:"suggestedUsername,omitempty"`
	ExpiresAt         int64  `json:"expiresAt,omitempty"`
}

// InviteInfo looks up an unconsumed, unexpired invite.
func (s *Service) InviteInfo(ctx context.Context, rawToken string) (InviteInfo, error) {
	var expiresAt int64
	var username string
	err := s.db.QueryRow(ctx,
		`SELECT i.expires_at, u.username FROM user_invites i JOIN users u ON u.id = i.user_id
		 WHERE i.token_hash = ? AND i.used_at IS NULL`, ids.SHA256Hex(rawToken),
	).Scan(&expiresAt, &username)
	if errors.Is(err, sql.ErrNoRows) {
		return InviteInfo{Valid: false}, nil
	}
	if err != nil {
		return InviteInfo{}, err
	}
	if expiresAt <= s.nowMillis() {
		return InviteInfo{Valid: false}, nil
	}
	return InviteInfo{Valid: true, SuggestedUsername: username, ExpiresAt: expiresAt}, nil
}

// AcceptInvite activates an invited account and creates a session.
func (s *Service) AcceptInvite(ctx context.Context, rawToken, username, pass string, meta Meta) (Session, error) {
	username = strings.TrimSpace(username)
	if !validUsername(username) {
		return Session{}, apierr.New("invalid_username", "Username must be 3–64 characters (letters, digits, . _ -)", http.StatusBadRequest, nil)
	}
	if jsLength(pass) < 8 {
		return Session{}, apierr.New("weak_password", "Password must be at least 8 characters", http.StatusBadRequest, nil)
	}
	var inviteID, userID string
	var expiresAt int64
	err := s.db.QueryRow(ctx,
		`SELECT id, user_id, expires_at FROM user_invites WHERE token_hash = ? AND used_at IS NULL`,
		ids.SHA256Hex(rawToken),
	).Scan(&inviteID, &userID, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && expiresAt <= s.nowMillis()) {
		return Session{}, apierr.Unauthorized("This setup link is invalid or has expired")
	}
	if err != nil {
		return Session{}, err
	}
	var takenID string
	err = s.db.QueryRow(ctx, `SELECT id FROM users WHERE username = ? AND id != ?`, username, userID).Scan(&takenID)
	if err == nil {
		return Session{}, apierr.New("conflict", fmt.Sprintf(`User "%s" already exists`, username), http.StatusConflict, nil)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Session{}, err
	}
	hash, err := password.Hash(pass)
	if err != nil {
		return Session{}, err
	}
	now := s.nowMillis()
	err = s.db.Tx(ctx, func(tx *db.Raw) error {
		var usedAt sql.NullInt64
		var freshExpires int64
		err := tx.QueryRow(ctx, `SELECT used_at, expires_at FROM user_invites WHERE id = ?`, inviteID).Scan(&usedAt, &freshExpires)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && (usedAt.Valid || freshExpires <= s.nowMillis())) {
			return apierr.Unauthorized("This setup link was already used or has expired")
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE user_invites SET used_at = ? WHERE id = ?`, now, inviteID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE users SET username = ?, password_hash = ?, disabled = 0, last_login_at = ? WHERE id = ?`, username, hash, now, userID)
		return err
	})
	if err != nil {
		return Session{}, err
	}
	s.audit(ctx, userID, "user.invite.accepted", username, metaDetail(meta.IP), "")
	return s.CreateSession(ctx, userID, meta)
}

// Meta carries request metadata for sessions and audit logs.
type Meta struct {
	IP        string
	UserAgent string
}

// Login verifies credentials and creates a session.
func (s *Service) Login(ctx context.Context, username, pass string, meta Meta) (Session, error) {
	row, err := s.getUserRowByUsername(ctx, username)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.disabled != 0) {
		if s.logger != nil {
			s.logger.Warn("login: user missing or disabled", "username", username, "found", err == nil)
		}
		return Session{}, apierr.Unauthorized("Invalid username or password")
	}
	if err != nil {
		return Session{}, err
	}
	ok, verifyErr := password.Verify(row.passwordHash, pass)
	if verifyErr != nil || !ok {
		if s.logger != nil {
			s.logger.Warn("login: password mismatch", "username", username)
		}
		detail := map[string]any{}
		if meta.IP != "" {
			detail["ip"] = meta.IP
		}
		s.audit(ctx, row.id, "auth.login.failed", username, detail, "")
		return Session{}, apierr.Unauthorized("Invalid username or password")
	}
	return s.CreateSession(ctx, row.id, meta)
}

// CreateSession inserts a new session for an active user.
func (s *Service) CreateSession(ctx context.Context, userID string, meta Meta) (Session, error) {
	row, err := s.getUserRow(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.disabled != 0) {
		return Session{}, apierr.Unauthorized("Account is disabled")
	}
	if err != nil {
		return Session{}, err
	}
	tokenValue := ids.Token(32)
	csrfToken := ids.Token(24)
	now := s.nowMillis()
	expiresAt := now + int64(s.idleMinutes)*60_000
	var ip, userAgent any
	if meta.IP != "" {
		ip = meta.IP
	}
	if meta.UserAgent != "" {
		userAgent = meta.UserAgent
	}
	if _, err := s.db.Exec(ctx,
		`INSERT INTO sessions (id, user_id, token_hash, csrf_token, created_at, expires_at, last_seen_at, ip, user_agent)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ids.NewULID(), row.id, ids.SHA256Hex(tokenValue), csrfToken, now, expiresAt, now, ip, userAgent,
	); err != nil {
		return Session{}, err
	}
	if _, err := s.db.Exec(ctx, `UPDATE users SET last_login_at = ? WHERE id = ?`, now, row.id); err != nil {
		return Session{}, err
	}
	s.audit(ctx, row.id, "auth.login", row.username, metaDetail(meta.IP), "")
	return Session{Token: tokenValue, CSRFToken: csrfToken, User: s.toUser(row)}, nil
}

// OIDCInput is the identity payload from an OIDC callback.
type OIDCInput struct {
	Issuer   string
	Subject  string
	Username string
	Email    string
	Role     Role
}

// LoginOIDC links an external identity and creates a session.
func (s *Service) LoginOIDC(ctx context.Context, input OIDCInput, meta Meta) (Session, error) {
	var userID string
	err := s.db.QueryRow(ctx, `SELECT user_id FROM oidc_identities WHERE issuer = ? AND subject = ?`, input.Issuer, input.Subject).Scan(&userID)
	now := s.nowMillis()
	if err == nil {
		var email any
		if input.Email != "" {
			email = input.Email
		}
		if _, err := s.db.Exec(ctx, `UPDATE oidc_identities SET last_login_at = ?, email = COALESCE(?, email) WHERE issuer = ? AND subject = ?`,
			now, email, input.Issuer, input.Subject); err != nil {
			return Session{}, err
		}
		return s.CreateSession(ctx, userID, meta)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Session{}, err
	}
	baseSource := input.Username
	if baseSource == "" && input.Email != "" {
		baseSource, _, _ = strings.Cut(input.Email, "@")
	}
	var cleaned strings.Builder
	for _, r := range baseSource {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
			cleaned.WriteRune(r)
		}
	}
	base := cleaned.String()
	if len(base) > 48 {
		base = base[:48]
	}
	if base == "" {
		base = "sso"
	}
	username := base
	for i := 2; ; i++ {
		var existing string
		err := s.db.QueryRow(ctx, `SELECT id FROM users WHERE username = ?`, username).Scan(&existing)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return Session{}, err
		}
		username = fmt.Sprintf("%s-%d", base, i)
	}
	id := ids.NewULID()
	hash, err := password.Hash(ids.Token(24))
	if err != nil {
		return Session{}, err
	}
	role := input.Role
	if role == "" {
		role = RoleUser
	}
	scope := ScopeLimited
	if role == RoleAdmin {
		scope = ScopeFull
	}
	err = s.db.Tx(ctx, func(tx *db.Raw) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO users (id, username, password_hash, role, created_at, disabled, access_scope) VALUES (?, ?, ?, ?, ?, 0, ?)`,
			id, username, hash, string(role), now, string(scope),
		); err != nil {
			return err
		}
		var email any
		if input.Email != "" {
			email = input.Email
		}
		_, err := tx.Exec(ctx,
			`INSERT INTO oidc_identities (id, user_id, issuer, subject, email, created_at, last_login_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			ids.NewULID(), id, input.Issuer, input.Subject, email, now, now,
		)
		return err
	})
	if err != nil {
		return Session{}, err
	}
	s.audit(ctx, id, "auth.oidc.created", username, map[string]any{"issuer": input.Issuer}, "")
	return s.CreateSession(ctx, id, meta)
}

// ValidateSession checks a session token and refreshes its sliding expiry.
func (s *Service) ValidateSession(ctx context.Context, sessionToken string) (*AuthContext, error) {
	var id, userID, csrfToken string
	var expiresAt, createdAt int64
	err := s.db.QueryRow(ctx, `SELECT id, user_id, expires_at, created_at, csrf_token FROM sessions WHERE token_hash = ?`,
		ids.SHA256Hex(sessionToken),
	).Scan(&id, &userID, &expiresAt, &createdAt, &csrfToken)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	now := s.nowMillis()
	absoluteExpiry := createdAt + int64(s.absDays)*86_400_000
	if expiresAt < now || absoluteExpiry < now {
		if _, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE id = ?`, id); err != nil {
			return nil, err
		}
		return nil, nil
	}
	row, err := s.getUserRow(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.disabled != 0) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if expiresAt-now < int64(s.idleMinutes)*60_000-60_000 {
		if _, err := s.db.Exec(ctx, `UPDATE sessions SET expires_at = ?, last_seen_at = ? WHERE id = ?`,
			now+int64(s.idleMinutes)*60_000, now, id); err != nil {
			return nil, err
		}
	}
	scope := ScopeFull
	if row.accessScope.Valid && row.accessScope.String != "" {
		scope = AccessScope(row.accessScope.String)
	}
	return &AuthContext{UserID: row.id, Username: row.username, Role: Role(row.role), AccessScope: scope, Via: "session"}, nil
}

// SessionCSRF returns the CSRF token bound to a session.
func (s *Service) SessionCSRF(ctx context.Context, sessionToken string) (string, error) {
	var token string
	err := s.db.QueryRow(ctx, `SELECT csrf_token FROM sessions WHERE token_hash = ?`, ids.SHA256Hex(sessionToken)).Scan(&token)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return token, err
}

// Logout deletes a session by token.
func (s *Service) Logout(ctx context.Context, sessionToken string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE token_hash = ?`, ids.SHA256Hex(sessionToken))
	return err
}

// ValidateAPIKey validates an API key.
func (s *Service) ValidateAPIKey(ctx context.Context, key string) (*AuthContext, error) {
	prefix := key
	if len(prefix) > 10 {
		prefix = prefix[:10]
	}
	row, err := s.getUserByPrefix(ctx, prefix)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !row.apiKeyHash.Valid || row.apiKeyHash.String == "" {
		return nil, nil
	}
	hash := ids.SHA256Hex(key)
	if !ids.SafeEqual(hash, row.apiKeyHash.String) {
		return nil, nil
	}
	scope := ScopeFull
	if row.accessScope.Valid && row.accessScope.String != "" {
		scope = AccessScope(row.accessScope.String)
	}
	return &AuthContext{UserID: row.id, Username: row.username, Role: Role(row.role), AccessScope: scope, Via: "apiKey"}, nil
}

// CreateAPIKey rotates and returns a new API key for a user.
func (s *Service) CreateAPIKey(ctx context.Context, userID string) (string, error) {
	var existing string
	err := s.db.QueryRow(ctx, `SELECT id FROM users WHERE id = ?`, userID).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		return "", apierr.NotFound("User")
	}
	if err != nil {
		return "", err
	}
	key := "why_" + ids.Token(24)
	prefix := key
	if len(prefix) > 10 {
		prefix = prefix[:10]
	}
	if _, err := s.db.Exec(ctx, `UPDATE users SET api_key_hash = ?, api_key_prefix = ? WHERE id = ?`, ids.SHA256Hex(key), prefix, userID); err != nil {
		return "", err
	}
	s.audit(ctx, userID, "auth.apikey.created", userID, nil, "")
	return key, nil
}

// RevokeAPIKey removes a user's API key.
func (s *Service) RevokeAPIKey(ctx context.Context, userID string) error {
	if _, err := s.db.Exec(ctx, `UPDATE users SET api_key_hash = NULL, api_key_prefix = NULL WHERE id = ?`, userID); err != nil {
		return err
	}
	s.audit(ctx, userID, "auth.apikey.revoked", userID, nil, "")
	return nil
}

// ChangePassword verifies the current password and updates it.
func (s *Service) ChangePassword(ctx context.Context, userID, currentPassword, newPassword string) error {
	row, err := s.getUserRow(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.NotFound("User")
	}
	if err != nil {
		return err
	}
	ok, verifyErr := password.Verify(row.passwordHash, currentPassword)
	if verifyErr != nil || !ok {
		return apierr.Unauthorized("Current password is incorrect")
	}
	if jsLength(newPassword) < 8 {
		return apierr.New("weak_password", "Password must be at least 8 characters", http.StatusBadRequest, nil)
	}
	hash, err := password.Hash(newPassword)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, hash, userID); err != nil {
		return err
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return err
	}
	s.audit(ctx, userID, "auth.password.changed", userID, nil, "")
	return nil
}

// ListUsers returns all users ordered by creation time.
func (s *Service) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.Query(ctx,
		`SELECT u.id, u.username, u.password_hash, u.role, u.api_key_hash, u.api_key_prefix, u.created_at, u.last_login_at, u.disabled, u.access_scope, u.request_auto_approve, u.request_auto_monitor, u.request_auto_search,
		        (SELECT MIN(i.expires_at) FROM user_invites i WHERE i.user_id = u.id AND i.used_at IS NULL AND i.expires_at > ?) AS invite_expires_at
		 FROM users u ORDER BY u.created_at`, s.nowMillis(),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		row, err := scanUserRow(rows, true)
		if err != nil {
			return nil, err
		}
		out = append(out, s.toUser(row))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out == nil {
		out = []User{}
	}
	return out, nil
}

// UpdateUserInput is a partial user update.
type UpdateUserInput struct {
	Role               *Role
	AccessScope        *AccessScope
	RequestAutoApprove *bool
	RequestAutoMonitor *bool
	RequestAutoSearch  *bool
	Disabled           *bool
}

// UpdateUser applies a partial update and returns the updated user.
func (s *Service) UpdateUser(ctx context.Context, userID string, patch UpdateUserInput) (User, error) {
	if _, err := s.getUserRow(ctx, userID); errors.Is(err, sql.ErrNoRows) {
		return User{}, apierr.NotFound("User")
	} else if err != nil {
		return User{}, err
	}
	if patch.Role != nil {
		if _, err := s.db.Exec(ctx, `UPDATE users SET role = ? WHERE id = ?`, string(*patch.Role), userID); err != nil {
			return User{}, err
		}
	}
	if patch.AccessScope != nil {
		if _, err := s.db.Exec(ctx, `UPDATE users SET access_scope = ? WHERE id = ?`, string(*patch.AccessScope), userID); err != nil {
			return User{}, err
		}
	}
	if patch.RequestAutoApprove != nil {
		if _, err := s.db.Exec(ctx, `UPDATE users SET request_auto_approve = ? WHERE id = ?`, boolInt(*patch.RequestAutoApprove), userID); err != nil {
			return User{}, err
		}
	}
	if patch.RequestAutoMonitor != nil {
		if _, err := s.db.Exec(ctx, `UPDATE users SET request_auto_monitor = ? WHERE id = ?`, boolInt(*patch.RequestAutoMonitor), userID); err != nil {
			return User{}, err
		}
	}
	if patch.RequestAutoSearch != nil {
		if _, err := s.db.Exec(ctx, `UPDATE users SET request_auto_search = ? WHERE id = ?`, boolInt(*patch.RequestAutoSearch), userID); err != nil {
			return User{}, err
		}
	}
	if patch.Disabled != nil {
		if _, err := s.db.Exec(ctx, `UPDATE users SET disabled = ? WHERE id = ?`, boolInt(*patch.Disabled), userID); err != nil {
			return User{}, err
		}
		if *patch.Disabled {
			if _, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
				return User{}, err
			}
		}
	}
	updated, err := s.getUserRow(ctx, userID)
	if err != nil {
		return User{}, err
	}
	return s.toUser(updated), nil
}

// DeleteUser removes a user and their dependent records.
func (s *Service) DeleteUser(ctx context.Context, actorID, userID string) error {
	if actorID == userID {
		return apierr.New("self_delete", "You cannot delete your own account", http.StatusBadRequest, nil)
	}
	var admins int64
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*) AS n FROM users WHERE role = 'admin' AND disabled = 0`).Scan(&admins); err != nil {
		return err
	}
	target, err := s.getUserRow(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.NotFound("User")
	}
	if err != nil {
		return err
	}
	if Role(target.role) == RoleAdmin && admins <= 1 {
		return apierr.New("last_admin", "Cannot delete the last administrator", http.StatusBadRequest, nil)
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return err
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM user_invites WHERE user_id = ?`, userID); err != nil {
		return err
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM user_media_identities WHERE user_id = ?`, userID); err != nil {
		return err
	}
	rows, err := s.db.Query(ctx, `SELECT id, user_map_json FROM media_server_connections WHERE user_map_json IS NOT NULL`)
	if err != nil {
		return err
	}
	type connection struct {
		id   string
		json string
	}
	var connections []connection
	for rows.Next() {
		var c connection
		if err := rows.Scan(&c.id, &c.json); err != nil {
			rows.Close()
			return err
		}
		connections = append(connections, c)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, c := range connections {
		var mapping map[string]string
		if err := json.Unmarshal([]byte(c.json), &mapping); err != nil {
			continue
		}
		filtered := make(map[string]string, len(mapping))
		for key, owner := range mapping {
			if owner != userID {
				filtered[key] = owner
			}
		}
		if len(filtered) != len(mapping) {
			encoded, err := json.Marshal(filtered)
			if err != nil {
				continue
			}
			if _, err := s.db.Exec(ctx, `UPDATE media_server_connections SET user_map_json = ? WHERE id = ?`, string(encoded), c.id); err != nil {
				return err
			}
		}
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM users WHERE id = ?`, userID); err != nil {
		return err
	}
	s.audit(ctx, actorID, "user.deleted", userID, nil, "")
	return nil
}

// RequireRole returns the context if it meets the minimum role.
func (s *Service) RequireRole(ctx *AuthContext, minimum Role) (AuthContext, error) {
	if ctx == nil {
		if s.disableAuth {
			return AuthContext{UserID: "system", Username: "system", Role: RoleAdmin, AccessScope: ScopeFull, Via: "apiKey"}, nil
		}
		return AuthContext{}, apierr.Unauthorized("")
	}
	if roleRank[ctx.Role] < roleRank[minimum] {
		return AuthContext{}, apierr.Forbidden("")
	}
	return *ctx, nil
}

// Audit logs an admin/user action. Failures are ignored to match Node.
func (s *Service) Audit(ctx context.Context, userID *string, action string, target *string, detail any, ip string) {
	s.auditRaw(ctx, userID, action, target, detail, ip)
}

func (s *Service) audit(ctx context.Context, userID, action, target string, detail any, ip string) {
	var userPtr, targetPtr *string
	if userID != "" {
		userPtr = &userID
	}
	if target != "" {
		targetPtr = &target
	}
	s.auditRaw(ctx, userPtr, action, targetPtr, detail, ip)
}

func (s *Service) auditRaw(ctx context.Context, userID *string, action string, target *string, detail any, ip string) {
	var detailJSON any
	if detail != nil {
		encoded, err := json.Marshal(detail)
		if err == nil {
			detailJSON = string(encoded)
		}
	}
	var ipValue any
	if ip != "" {
		ipValue = ip
	}
	_, _ = s.db.Exec(ctx,
		`INSERT INTO audit_log (id, at, user_id, action, target, detail, ip) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		ids.NewULID(), s.nowMillis(), nullableString(userID), action, nullableString(target), detailJSON, ipValue,
	)
}

func metaDetail(ip string) map[string]any {
	detail := map[string]any{}
	if ip != "" {
		detail["ip"] = ip
	}
	return detail
}

func nullableString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

type userRow struct {
	id              string
	username        string
	passwordHash    string
	role            string
	apiKeyHash      sql.NullString
	apiKeyPrefix    sql.NullString
	createdAt       int64
	lastLoginAt     sql.NullInt64
	disabled        int64
	accessScope     sql.NullString
	autoApprove     int64
	autoMonitor     int64
	autoSearch      int64
	inviteExpiresAt sql.NullInt64
}

type scanner interface {
	Scan(dest ...any) error
}

const userColumns = `id, username, password_hash, role, api_key_hash, api_key_prefix, created_at, last_login_at, disabled, access_scope, request_auto_approve, request_auto_monitor, request_auto_search`

func scanUserRow(row scanner, withInvite bool) (userRow, error) {
	var u userRow
	dest := []any{&u.id, &u.username, &u.passwordHash, &u.role, &u.apiKeyHash, &u.apiKeyPrefix, &u.createdAt, &u.lastLoginAt, &u.disabled, &u.accessScope, &u.autoApprove, &u.autoMonitor, &u.autoSearch}
	if withInvite {
		dest = append(dest, &u.inviteExpiresAt)
	}
	err := row.Scan(dest...)
	return u, err
}

func (s *Service) getUserRow(ctx context.Context, userID string) (userRow, error) {
	return s.scanSingle(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, userID)
}

func (s *Service) getUserRowByUsername(ctx context.Context, username string) (userRow, error) {
	return s.scanSingle(ctx, `SELECT `+userColumns+` FROM users WHERE username = ?`, username)
}

func (s *Service) getUserByPrefix(ctx context.Context, prefix string) (userRow, error) {
	return s.scanSingle(ctx, `SELECT `+userColumns+` FROM users WHERE api_key_prefix = ? AND disabled = 0`, prefix)
}

func (s *Service) scanSingle(ctx context.Context, query string, args ...any) (userRow, error) {
	return scanUserRow(s.db.QueryRow(ctx, query, args...), false)
}

func (s *Service) toUser(row userRow) User {
	scope := ScopeFull
	if row.accessScope.Valid && row.accessScope.String != "" {
		scope = AccessScope(row.accessScope.String)
	}
	user := User{
		ID:                 row.id,
		Username:           row.username,
		Role:               Role(row.role),
		AccessScope:        scope,
		RequestAutoApprove: row.autoApprove != 0,
		RequestAutoMonitor: row.autoMonitor != 0,
		RequestAutoSearch:  row.autoSearch != 0,
		CreatedAt:          row.createdAt,
		Disabled:           row.disabled != 0,
		InvitePending:      row.inviteExpiresAt.Valid,
	}
	if row.lastLoginAt.Valid {
		v := row.lastLoginAt.Int64
		user.LastLoginAt = &v
	}
	if row.apiKeyPrefix.Valid {
		v := row.apiKeyPrefix.String
		user.APIKeyPrefix = &v
	}
	if row.inviteExpiresAt.Valid {
		v := row.inviteExpiresAt.Int64
		user.InviteExpiresAt = &v
	}
	return user
}
