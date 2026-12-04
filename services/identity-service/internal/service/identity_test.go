package service

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltira/notely/pkg/apperr"
	pkgjwt "github.com/maltira/notely/pkg/jwt"
	"github.com/maltira/notely/services/identity-service/internal/crypto"
	"github.com/maltira/notely/services/identity-service/internal/domain"
	"github.com/maltira/notely/services/identity-service/internal/repository"
	"github.com/pquerna/otp/totp"
)

type memRepo struct {
	mu       sync.Mutex
	users    map[string]*domain.User
	sessions map[string]*domain.Session
}

func newMemRepo() *memRepo {
	return &memRepo{
		users:    make(map[string]*domain.User),
		sessions: make(map[string]*domain.Session),
	}
}

func (m *memRepo) CreateUser(_ context.Context, name, email, passwordHash, role string) (*domain.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, u := range m.users {
		if u.Email == email {
			return nil, repository.ErrAlreadyExists
		}
	}
	u := &domain.User{
		ID:              uuid.NewString(),
		Name:            name,
		Email:           email,
		PasswordHash:    passwordHash,
		Role:            role,
		TwoFactorMethod: domain.TwoFactorNone,
		LastVisitAt:     time.Now().UTC(),
		CreatedAt:       time.Now().UTC(),
		UpdatedAt:       time.Now().UTC(),
	}
	m.users[u.ID] = u
	cp := *u
	return &cp, nil
}

func (m *memRepo) GetUserByID(_ context.Context, id string) (*domain.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return nil, repository.ErrNotFound
	}
	cp := *u
	return &cp, nil
}

func (m *memRepo) GetUserByEmail(_ context.Context, email string) (*domain.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	target := strings.ToLower(email)
	for _, u := range m.users {
		if strings.ToLower(u.Email) == target {
			cp := *u
			return &cp, nil
		}
	}
	return nil, repository.ErrNotFound
}

func (m *memRepo) UpdateProfile(_ context.Context, userID string, patch domain.ProfilePatch) (*domain.User, *string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[userID]
	if !ok {
		return nil, nil, repository.ErrNotFound
	}
	var prevAvatar *string
	if patch.Name != nil {
		u.Name = *patch.Name
	}
	if patch.SetDesc {
		u.Description = patch.Description
	}
	if patch.SetAvatar {
		if u.AvatarMediaID != nil && (patch.AvatarMediaID == nil || *u.AvatarMediaID != *patch.AvatarMediaID) {
			v := *u.AvatarMediaID
			prevAvatar = &v
		}
		u.AvatarURL = patch.AvatarURL
		u.AvatarMediaID = patch.AvatarMediaID
	}
	u.UpdatedAt = time.Now().UTC()
	cp := *u
	return &cp, prevAvatar, nil
}

func (m *memRepo) UpdateEmail(_ context.Context, userID, email string) (*domain.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[userID]
	if !ok {
		return nil, repository.ErrNotFound
	}
	for id, other := range m.users {
		if id != userID && strings.EqualFold(other.Email, email) {
			return nil, repository.ErrAlreadyExists
		}
	}
	u.Email = email
	u.UpdatedAt = time.Now().UTC()
	cp := *u
	return &cp, nil
}

func (m *memRepo) UpdatePasswordAndRevokeSessions(_ context.Context, userID, passwordHash, keepSessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[userID]
	if !ok {
		return repository.ErrNotFound
	}
	u.PasswordHash = passwordHash
	u.UpdatedAt = time.Now().UTC()
	now := time.Now().UTC()
	for _, s := range m.sessions {
		if s.UserID == userID && s.RevokedAt == nil && (keepSessionID == "" || s.ID != keepSessionID) {
			s.RevokedAt = &now
		}
	}
	return nil
}

func (m *memRepo) UpdateTwoFactor(_ context.Context, userID, method string, totpSecretEnc *string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[userID]
	if !ok {
		return repository.ErrNotFound
	}
	u.TwoFactorMethod = method
	u.TOTPSecretEnc = totpSecretEnc
	u.UpdatedAt = time.Now().UTC()
	return nil
}

func (m *memRepo) AdminUpdateUser(_ context.Context, userID string, patch domain.AdminUserPatch) (*domain.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[userID]
	if !ok {
		return nil, repository.ErrNotFound
	}
	if patch.Name != nil {
		u.Name = *patch.Name
	}
	if patch.Email != nil {
		for id, other := range m.users {
			if id != userID && strings.EqualFold(other.Email, *patch.Email) {
				return nil, repository.ErrAlreadyExists
			}
		}
		u.Email = *patch.Email
	}
	if patch.SetDesc {
		u.Description = patch.Description
	}
	if patch.Role != nil {
		u.Role = *patch.Role
	}
	if patch.IsBlock != nil {
		u.IsBlock = *patch.IsBlock
		if *patch.IsBlock {
			now := time.Now().UTC()
			for _, s := range m.sessions {
				if s.UserID == userID && s.RevokedAt == nil {
					s.RevokedAt = &now
				}
			}
		}
	}
	u.UpdatedAt = time.Now().UTC()
	cp := *u
	return &cp, nil
}

func (m *memRepo) UpdateLastVisit(_ context.Context, userID string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if u, ok := m.users[userID]; ok {
		u.LastVisitAt = at
	}
	return nil
}

func (m *memRepo) DeleteUser(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.users[id]; !ok {
		return repository.ErrNotFound
	}
	delete(m.users, id)
	return nil
}

func (m *memRepo) ListUsers(_ context.Context, f domain.ListUsersFilter) ([]domain.User, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q := strings.ToLower(strings.TrimSpace(f.Search))
	var out []domain.User
	for _, u := range m.users {
		if q != "" {
			matchName := strings.Contains(strings.ToLower(u.Name), q)
			matchEmail := f.SearchEmail && strings.Contains(strings.ToLower(u.Email), q)
			if !matchName && !matchEmail {
				continue
			}
		}
		out = append(out, *u)
	}
	return out, int64(len(out)), nil
}

func (m *memRepo) GetUsersByIDs(_ context.Context, ids []string) (map[string]domain.UserSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]domain.UserSummary)
	for _, id := range ids {
		if u, ok := m.users[id]; ok {
			out[id] = domain.UserSummary{ID: u.ID, Name: u.Name, Role: u.Role, IsBlock: u.IsBlock}
		}
	}
	return out, nil
}

func (m *memRepo) CheckUserAccess(_ context.Context, userID, sessionID string) (*domain.UserAccess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[userID]
	if !ok {
		return &domain.UserAccess{Exists: false}, nil
	}
	sessionActive := true
	if sessionID != "" {
		s, ok := m.sessions[sessionID]
		sessionActive = ok && s.UserID == userID && s.RevokedAt == nil && s.ExpiresAt.After(time.Now().UTC())
	}
	return &domain.UserAccess{Exists: true, IsBlock: u.IsBlock, Role: u.Role, SessionActive: sessionActive}, nil
}

func (m *memRepo) CreateSession(_ context.Context, s *domain.Session) (*domain.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *s
	cp.ID = uuid.NewString()
	cp.CreatedAt = time.Now().UTC()
	cp.LastUsedAt = cp.CreatedAt
	m.sessions[cp.ID] = &cp
	res := cp
	return &res, nil
}

func (m *memRepo) GetSessionByRefreshHash(_ context.Context, hash string) (*domain.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		if s.RefreshTokenHash == hash {
			cp := *s
			return &cp, nil
		}
	}
	return nil, repository.ErrNotFound
}

func (m *memRepo) RotateSession(_ context.Context, sessionID, expectedOldHash, newHash, ip, ua, device string, newExpiresAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[sessionID]
	if !ok || s.RevokedAt != nil || s.RefreshTokenHash != expectedOldHash || !s.ExpiresAt.After(time.Now().UTC()) {
		return repository.ErrNotFound
	}
	s.RefreshTokenHash = newHash
	s.IP = ip
	s.UserAgent = ua
	s.DeviceName = device
	s.ExpiresAt = newExpiresAt
	s.LastUsedAt = time.Now().UTC()
	return nil
}

func (m *memRepo) ListActiveSessions(_ context.Context, userID string) ([]domain.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.Session
	for _, s := range m.sessions {
		if s.UserID == userID && s.RevokedAt == nil && s.ExpiresAt.After(time.Now().UTC()) {
			out = append(out, *s)
		}
	}
	return out, nil
}

func (m *memRepo) RevokeSession(_ context.Context, userID, sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[sessionID]
	if !ok || s.UserID != userID || s.RevokedAt != nil {
		return repository.ErrNotFound
	}
	now := time.Now().UTC()
	s.RevokedAt = &now
	return nil
}

func (m *memRepo) RevokeOtherSessions(_ context.Context, userID, keepSessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	for _, s := range m.sessions {
		if s.UserID == userID && s.ID != keepSessionID && s.RevokedAt == nil {
			s.RevokedAt = &now
		}
	}
	return nil
}

func (m *memRepo) RevokeAllSessions(_ context.Context, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	for _, s := range m.sessions {
		if s.UserID == userID && s.RevokedAt == nil {
			s.RevokedAt = &now
		}
	}
	return nil
}

type memStore struct {
	mu                sync.Mutex
	challenges        map[string]repository.TwoFactorChallenge
	attempts          map[string]int64
	cooldowns         map[string]bool
	usedTOTP          map[string]bool
	totpPending       map[string]string
	emailEnableCodes  map[string]string
	emailDisableCodes map[string]string
	pwdTokens         map[string]string
	invalidated       []string
	revokedSessions   []string
	revokedUsers      map[string]string
}

func newMemStore() *memStore {
	return &memStore{
		challenges:        make(map[string]repository.TwoFactorChallenge),
		attempts:          make(map[string]int64),
		cooldowns:         make(map[string]bool),
		usedTOTP:          make(map[string]bool),
		totpPending:       make(map[string]string),
		emailEnableCodes:  make(map[string]string),
		emailDisableCodes: make(map[string]string),
		pwdTokens:         make(map[string]string),
		revokedUsers:      make(map[string]string),
	}
}

func (s *memStore) SaveTwoFactorChallenge(_ context.Context, id string, ch repository.TwoFactorChallenge, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.challenges[id] = ch
	return nil
}

func (s *memStore) GetTwoFactorChallenge(_ context.Context, id string) (*repository.TwoFactorChallenge, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch, ok := s.challenges[id]
	if !ok {
		return nil, repository.ErrNotFound
	}
	return &ch, nil
}

func (s *memStore) AtomicConsumeChallenge(_ context.Context, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.challenges[id]; !ok {
		return false, nil
	}
	delete(s.challenges, id)
	return true, nil
}

func (s *memStore) DeleteTwoFactorChallenge(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.challenges, id)
	return nil
}

func (s *memStore) IncrementTwoFactorAttempts(_ context.Context, scope, id string, _ time.Duration) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := scope + ":" + id
	s.attempts[key]++
	return s.attempts[key], nil
}

func (s *memStore) AcquireTwoFactorCooldown(_ context.Context, scope, userID string, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := scope + ":" + userID
	if s.cooldowns[key] {
		return false, nil
	}
	s.cooldowns[key] = true
	return true, nil
}

func (s *memStore) MarkTOTPCodeUsed(_ context.Context, userID, code string, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := userID + ":" + code
	if s.usedTOTP[key] {
		return false, nil
	}
	s.usedTOTP[key] = true
	return true, nil
}

func (s *memStore) SavePendingTOTPSecret(_ context.Context, uid, enc string, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.totpPending[uid] = enc
	delete(s.attempts, "totp-enable:"+uid)
	return nil
}

func (s *memStore) GetPendingTOTPSecret(_ context.Context, uid string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.totpPending[uid]
	if !ok {
		return "", repository.ErrNotFound
	}
	return v, nil
}

func (s *memStore) DeletePendingTOTPSecret(_ context.Context, uid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.totpPending, uid)
	delete(s.attempts, "totp-enable:"+uid)
	return nil
}

func (s *memStore) SaveEmailEnableCode(_ context.Context, uid, hash string, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emailEnableCodes[uid] = hash
	delete(s.attempts, "email-enable:"+uid)
	return nil
}

func (s *memStore) GetEmailEnableCode(_ context.Context, uid string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.emailEnableCodes[uid]
	if !ok {
		return "", repository.ErrNotFound
	}
	return v, nil
}

func (s *memStore) DeleteEmailEnableCode(_ context.Context, uid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.emailEnableCodes, uid)
	delete(s.attempts, "email-enable:"+uid)
	return nil
}

func (s *memStore) SaveEmailDisableCode(_ context.Context, uid, hash string, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emailDisableCodes[uid] = hash
	delete(s.attempts, "email-disable:"+uid)
	return nil
}

func (s *memStore) GetEmailDisableCode(_ context.Context, uid string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.emailDisableCodes[uid]
	if !ok {
		return "", repository.ErrNotFound
	}
	return v, nil
}

func (s *memStore) DeleteEmailDisableCode(_ context.Context, uid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.emailDisableCodes, uid)
	delete(s.attempts, "email-disable:"+uid)
	return nil
}

func (s *memStore) SavePasswordResetToken(_ context.Context, hash, uid string, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pwdTokens[hash] = uid
	return nil
}

func (s *memStore) ConsumePasswordResetToken(_ context.Context, hash string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	uid, ok := s.pwdTokens[hash]
	if !ok {
		return "", repository.ErrNotFound
	}
	delete(s.pwdTokens, hash)
	return uid, nil
}

func (s *memStore) InvalidateUserCache(_ context.Context, uid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidated = append(s.invalidated, uid)
	return nil
}

func (s *memStore) MarkSessionRevoked(_ context.Context, sessionID string, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revokedSessions = append(s.revokedSessions, sessionID)
	return nil
}

func (s *memStore) MarkUserSessionsRevoked(_ context.Context, userID, keepSessionID string, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revokedUsers[userID] = keepSessionID
	return nil
}

type fakeMailer struct {
	mu             sync.Mutex
	lastCode       string
	lastResetToken string
}

func (f *fakeMailer) SendTwoFactorCode(_ context.Context, _, code string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastCode = code
	return nil
}

func (f *fakeMailer) SendPasswordReset(_ context.Context, _, _, token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastResetToken = token
	return nil
}

type fakePublisher struct {
	mu     sync.Mutex
	topics []string
}

func (f *fakePublisher) Publish(_ context.Context, topic, _ string, _ any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.topics = append(f.topics, topic)
	return nil
}

func newTestService(t *testing.T) (*IdentityService, *memRepo, *memStore, *fakeMailer, *fakePublisher) {
	t.Helper()
	repo := newMemRepo()
	store := newMemStore()
	mail := &fakeMailer{}
	pub := &fakePublisher{}
	jwtMgr, err := pkgjwt.NewManager("test-secret-key-at-least-32-bytes!!", 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ciph, err := crypto.NewCipher("", "test-secret-key-at-least-32-bytes!!", "development")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	svc := NewIdentityService(repo, store, jwtMgr, ciph, mail, pub, log, Options{
		RefreshTTL:      time.Hour,
		VerificationTTL: 15 * time.Minute,
		FrontendURL:     "http://localhost:8080",
	})
	return svc, repo, store, mail, pub
}

func TestRegisterRefreshAndBlockRevokesSessions(t *testing.T) {
	ctx := context.Background()
	svc, _, store, _, _ := newTestService(t)

	meta := domain.ClientMeta{
		IP:        "10.0.0.5",
		UserAgent: "Mozilla/5.0 (X11; Linux x86_64) Chrome/131.0.0.0 Safari/537.36",
	}
	user, tokens, err := svc.Register(ctx, "Alice", "alice@example.com", "Password#123", meta)
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	sessions, err := svc.ListSessions(ctx, user.ID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("expected 1 active session, got %d (err=%v)", len(sessions), err)
	}
	if sessions[0].IP != "10.0.0.5" || sessions[0].DeviceName != "Chrome on Linux" {
		t.Fatalf("unexpected session metadata: %+v", sessions[0])
	}

	// ротация refresh-токена
	_, rotated, err := svc.Refresh(ctx, tokens.RefreshToken, meta)
	if err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	if rotated.RefreshToken == tokens.RefreshToken {
		t.Fatal("expected refresh token rotation")
	}

	// блокировка атомарно отзывает все активные сессии, помечает отзыв в Redis и сбрасывает кэш
	if _, err := svc.AdminSetUserBlock(ctx, user.ID, true); err != nil {
		t.Fatalf("AdminSetUserBlock failed: %v", err)
	}
	if len(store.invalidated) == 0 {
		t.Fatal("expected user cache invalidation on block")
	}
	if _, ok := store.revokedUsers[user.ID]; !ok {
		t.Fatal("expected user sessions to be marked revoked in Redis on block")
	}
	if _, _, err := svc.Refresh(ctx, rotated.RefreshToken, meta); err == nil {
		t.Fatal("expected refresh to fail after block")
	}
}

func TestTwoFactorAndPasswordReset(t *testing.T) {
	ctx := context.Background()
	svc, _, store, mail, pub := newTestService(t)
	meta := domain.ClientMeta{IP: "127.0.0.1", UserAgent: "curl/8.0"}

	user, tokens, err := svc.Register(ctx, "Bob", "bob@example.com", "SecretPass1!", meta)
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	// 1. Настройка и включение TOTP 2FA
	secret, _, err := svc.SetupTOTP(ctx, user.ID)
	if err != nil {
		t.Fatalf("SetupTOTP failed: %v", err)
	}
	now := time.Now().UTC()
	enableCode, err := totp.GenerateCode(secret, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.EnableTwoFactor(ctx, user.ID, domain.TwoFactorTOTP, enableCode); err != nil {
		t.Fatalf("EnableTwoFactor TOTP failed: %v", err)
	}

	// 2. Попытка перезаписать активную 2FA без предварительного отключения -> 409 Conflict
	if _, _, err := svc.SetupTOTP(ctx, user.ID); err == nil {
		t.Fatal("expected SetupTOTP to fail when 2FA is already enabled")
	} else if apperr.FromGRPC(apperr.ToGRPC(err)).HTTPStatus != 409 {
		t.Fatalf("expected 409 on SetupTOTP with active 2FA, got %d", apperr.FromGRPC(apperr.ToGRPC(err)).HTTPStatus)
	}
	if err := svc.EnableTwoFactor(ctx, user.ID, domain.TwoFactorEmail, ""); err == nil {
		t.Fatal("expected EnableTwoFactor to fail when 2FA is already enabled")
	}

	// 3. Вход по TOTP с кодом из соседнего окна (допустимый skew +1, не replay)
	loginRes, err := svc.Login(ctx, "bob@example.com", "SecretPass1!", meta)
	if err != nil || !loginRes.TwoFactorRequired || loginRes.ChallengeID == "" {
		t.Fatalf("expected 2FA challenge, got %+v err=%v", loginRes, err)
	}
	nextStepCode, err := totp.GenerateCode(secret, now.Add(30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifyTwoFactor(ctx, loginRes.ChallengeID, nextStepCode, meta); err != nil {
		t.Fatalf("VerifyTwoFactor TOTP failed: %v", err)
	}

	// 4. Отключение TOTP требует и пароль, и валидный TOTP-код (шаг -1, не replay)
	if _, err := svc.DisableTwoFactor(ctx, user.ID, "SecretPass1!", ""); err == nil {
		t.Fatal("expected DisableTwoFactor TOTP to require code")
	}
	prevStepCode, err := totp.GenerateCode(secret, now.Add(-30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	codeSent, err := svc.DisableTwoFactor(ctx, user.ID, "SecretPass1!", prevStepCode)
	if err != nil || codeSent {
		t.Fatalf("DisableTwoFactor TOTP failed: codeSent=%v err=%v", codeSent, err)
	}

	// 5. Включение Email 2FA (с проверкой cooldown на мгновенный повтор) и вход по коду из письма
	if err := svc.EnableTwoFactor(ctx, user.ID, domain.TwoFactorEmail, ""); err != nil {
		t.Fatalf("EnableTwoFactor Email step 1 failed: %v", err)
	}
	if mail.lastCode == "" {
		t.Fatal("expected email 2FA code to be sent")
	}
	if err := svc.EnableTwoFactor(ctx, user.ID, domain.TwoFactorEmail, ""); err == nil {
		t.Fatal("expected cooldown error on immediate email resend")
	} else if apperr.FromGRPC(apperr.ToGRPC(err)).HTTPStatus != 429 {
		t.Fatalf("expected 429 cooldown, got %d", apperr.FromGRPC(apperr.ToGRPC(err)).HTTPStatus)
	}
	if err := svc.EnableTwoFactor(ctx, user.ID, domain.TwoFactorEmail, mail.lastCode); err != nil {
		t.Fatalf("EnableTwoFactor Email step 2 failed: %v", err)
	}

	emailLogin, err := svc.Login(ctx, "bob@example.com", "SecretPass1!", meta)
	if err != nil || !emailLogin.TwoFactorRequired || emailLogin.TwoFactorMethod != domain.TwoFactorEmail {
		t.Fatalf("expected email 2FA challenge, got %+v err=%v", emailLogin, err)
	}
	if _, _, err := svc.VerifyTwoFactor(ctx, emailLogin.ChallengeID, mail.lastCode, meta); err != nil {
		t.Fatalf("VerifyTwoFactor Email failed: %v", err)
	}

	// 6. Отключение Email 2FA: шаг 1 отправляет код, шаг 2 подтверждает и отключает
	codeSent, err = svc.DisableTwoFactor(ctx, user.ID, "SecretPass1!", "")
	if err != nil || !codeSent {
		t.Fatalf("DisableTwoFactor Email step 1 failed: codeSent=%v err=%v", codeSent, err)
	}
	codeSent, err = svc.DisableTwoFactor(ctx, user.ID, "SecretPass1!", mail.lastCode)
	if err != nil || codeSent {
		t.Fatalf("DisableTwoFactor Email step 2 failed: codeSent=%v err=%v", codeSent, err)
	}

	// 7. Сброс пароля по почте атомарно отзывает все активные сессии
	if err := svc.RequestPasswordReset(ctx, "bob@example.com"); err != nil {
		t.Fatalf("RequestPasswordReset failed: %v", err)
	}
	if mail.lastResetToken == "" {
		t.Fatal("expected password reset email to be sent")
	}
	if err := svc.ConfirmPasswordReset(ctx, mail.lastResetToken, "NewPass#2026"); err != nil {
		t.Fatalf("ConfirmPasswordReset failed: %v", err)
	}
	if _, ok := store.revokedUsers[user.ID]; !ok {
		t.Fatal("expected Redis session revocation after password reset")
	}
	if _, _, err := svc.Refresh(ctx, tokens.RefreshToken, meta); err == nil {
		t.Fatal("expected old session to be revoked after password reset")
	}

	// 8. Удаление аккаунта публикует user.deleted
	if err := svc.DeleteAccount(ctx, user.ID, "NewPass#2026"); err != nil {
		t.Fatalf("DeleteAccount failed: %v", err)
	}
	if len(pub.topics) != 1 || pub.topics[0] != "user.deleted" {
		t.Fatalf("expected user.deleted event, got %v", pub.topics)
	}

	// 9. Неверный email и короткий пароль при регистрации -> 400
	if _, _, err := svc.Register(ctx, "X", "bad-email", "123", meta); err == nil {
		t.Fatal("expected validation error")
	} else if appErr := apperr.FromGRPC(apperr.ToGRPC(err)); appErr.HTTPStatus != 400 {
		t.Fatalf("expected 400, got %d", appErr.HTTPStatus)
	}
}
