package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/maltira/notely/pkg/apperr"
	pkgjwt "github.com/maltira/notely/pkg/jwt"
	"github.com/maltira/notely/pkg/kafka"
	"github.com/maltira/notely/pkg/logger"
	"github.com/maltira/notely/pkg/useragent"
	"github.com/maltira/notely/services/identity-service/internal/crypto"
	"github.com/maltira/notely/services/identity-service/internal/domain"
	"github.com/maltira/notely/services/identity-service/internal/mailer"
	"github.com/maltira/notely/services/identity-service/internal/repository"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

const (
	maxTwoFactorAttempts = 5
	totpReplayTTL        = 90 * time.Second
	twoFactorCooldownTTL = 30 * time.Second
	allowedPasswordSyms  = "!@#$%^&*()-_=+[]{}.,?/:;~"
	maxDescriptionRunes  = 500
	maxAvatarURLLen      = 512
)

// dummyPasswordHash выравнивает время ответа Login при несуществующем email (защита от timing attack).
var dummyPasswordHash = func() []byte {
	h, err := bcrypt.GenerateFromPassword([]byte("DummyPass#123456"), bcrypt.DefaultCost)
	if err != nil {
		panic(err)
	}
	return h
}()

type UserRepository interface {
	CreateUser(ctx context.Context, name, email, passwordHash, role string) (*domain.User, error)
	GetUserByID(ctx context.Context, id string) (*domain.User, error)
	GetUserByEmail(ctx context.Context, email string) (*domain.User, error)
	UpdateProfile(ctx context.Context, userID string, patch domain.ProfilePatch) (*domain.User, *string, error)
	UpdateEmail(ctx context.Context, userID, email string) (*domain.User, error)
	UpdatePasswordAndRevokeSessions(ctx context.Context, userID, passwordHash, keepSessionID string) error
	UpdateTwoFactor(ctx context.Context, userID, method string, totpSecretEnc *string) error
	AdminUpdateUser(ctx context.Context, userID string, patch domain.AdminUserPatch) (*domain.User, error)
	UpdateLastVisit(ctx context.Context, userID string, at time.Time) error
	DeleteUser(ctx context.Context, id string) error
	ListUsers(ctx context.Context, f domain.ListUsersFilter) ([]domain.User, int64, error)
	GetUsersByIDs(ctx context.Context, ids []string) (map[string]domain.UserSummary, error)
	CheckUserAccess(ctx context.Context, userID, sessionID string) (*domain.UserAccess, error)
	CreateSession(ctx context.Context, s *domain.Session) (*domain.Session, error)
	GetSessionByRefreshHash(ctx context.Context, hash string) (*domain.Session, error)
	RotateSession(ctx context.Context, sessionID, expectedOldHash, newHash, ip, ua, device string, newExpiresAt time.Time) error
	ListActiveSessions(ctx context.Context, userID string) ([]domain.Session, error)
	RevokeSession(ctx context.Context, userID, sessionID string) error
	RevokeOtherSessions(ctx context.Context, userID, keepSessionID string) error
	RevokeAllSessions(ctx context.Context, userID string) error
}

type StateStore interface {
	SaveTwoFactorChallenge(ctx context.Context, challengeID string, ch repository.TwoFactorChallenge, ttl time.Duration) error
	GetTwoFactorChallenge(ctx context.Context, challengeID string) (*repository.TwoFactorChallenge, error)
	AtomicConsumeChallenge(ctx context.Context, challengeID string) (bool, error)
	DeleteTwoFactorChallenge(ctx context.Context, challengeID string) error
	IncrementTwoFactorAttempts(ctx context.Context, scope, id string, ttl time.Duration) (int64, error)
	AcquireTwoFactorCooldown(ctx context.Context, scope, userID string, ttl time.Duration) (bool, error)
	MarkTOTPCodeUsed(ctx context.Context, userID, code string, ttl time.Duration) (bool, error)
	SavePendingTOTPSecret(ctx context.Context, userID, secretEnc string, ttl time.Duration) error
	GetPendingTOTPSecret(ctx context.Context, userID string) (string, error)
	DeletePendingTOTPSecret(ctx context.Context, userID string) error
	SaveEmailEnableCode(ctx context.Context, userID, codeHMAC string, ttl time.Duration) error
	GetEmailEnableCode(ctx context.Context, userID string) (string, error)
	DeleteEmailEnableCode(ctx context.Context, userID string) error
	SaveEmailDisableCode(ctx context.Context, userID, codeHMAC string, ttl time.Duration) error
	GetEmailDisableCode(ctx context.Context, userID string) (string, error)
	DeleteEmailDisableCode(ctx context.Context, userID string) error
	SavePasswordResetToken(ctx context.Context, tokenHash, userID string, ttl time.Duration) error
	ConsumePasswordResetToken(ctx context.Context, tokenHash string) (string, error)
	InvalidateUserCache(ctx context.Context, userID string) error
	MarkSessionRevoked(ctx context.Context, sessionID string, ttl time.Duration) error
	MarkUserSessionsRevoked(ctx context.Context, userID, keepSessionID string, ttl time.Duration) error
}

type EventPublisher interface {
	Publish(ctx context.Context, topic, key string, event any) error
}

type Options struct {
	AccessTTL       time.Duration
	RefreshTTL      time.Duration
	VerificationTTL time.Duration
	FrontendURL     string
}

type IdentityService struct {
	repo      UserRepository
	store     StateStore
	jwtMgr    *pkgjwt.Manager
	cipher    *crypto.Cipher
	mailer    mailer.Sender
	publisher EventPublisher
	log       *slog.Logger
	opts      Options
}

func NewIdentityService(
	repo UserRepository,
	store StateStore,
	jwtMgr *pkgjwt.Manager,
	cipher *crypto.Cipher,
	mailSender mailer.Sender,
	publisher EventPublisher,
	log *slog.Logger,
	opts Options,
) *IdentityService {
	if opts.AccessTTL <= 0 {
		opts.AccessTTL = 15 * time.Minute
	}
	if opts.RefreshTTL <= 0 {
		opts.RefreshTTL = 30 * 24 * time.Hour
	}
	if opts.VerificationTTL <= 0 {
		opts.VerificationTTL = 15 * time.Minute
	}
	return &IdentityService{
		repo:      repo,
		store:     store,
		jwtMgr:    jwtMgr,
		cipher:    cipher,
		mailer:    mailSender,
		publisher: publisher,
		log:       log,
		opts:      opts,
	}
}

type LoginResult struct {
	TwoFactorRequired bool
	ChallengeID       string
	TwoFactorMethod   string
	User              *domain.User
	Tokens            *domain.AuthTokens
}

func (s *IdentityService) Register(ctx context.Context, name, email, password string, client domain.ClientMeta) (*domain.User, *domain.AuthTokens, error) {
	name = strings.TrimSpace(name)
	email = strings.ToLower(strings.TrimSpace(email))
	if err := validateName(name); err != nil {
		return nil, nil, err
	}
	if err := validateEmail(email); err != nil {
		return nil, nil, err
	}
	if err := validatePassword(password); err != nil {
		return nil, nil, err
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, nil, apperr.Internal("Ошибка хэширования пароля", err)
	}

	user, err := s.repo.CreateUser(ctx, name, email, string(hash), domain.RoleUser)
	if err != nil {
		if errors.Is(err, repository.ErrAlreadyExists) {
			return nil, nil, apperr.Conflict(apperr.ReasonAlreadyExists, "Пользователь с таким email уже существует")
		}
		return nil, nil, apperr.Internal("Не удалось создать пользователя", err)
	}

	tokens, err := s.issueSessionTokens(ctx, user, client)
	if err != nil {
		return nil, nil, err
	}
	return user, tokens, nil
}

func (s *IdentityService) Login(ctx context.Context, email, password string, client domain.ClientMeta) (*LoginResult, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || password == "" {
		return nil, apperr.InvalidArgument(apperr.ReasonInvalidCredentials, "Укажите email и пароль")
	}
	if len(password) > 72 {
		// не вызываем bcrypt на длинном пароле, но сохраняем константное время
		_ = bcrypt.CompareHashAndPassword(dummyPasswordHash, []byte("invalid-len"))
		return nil, apperr.Unauthenticated(apperr.ReasonInvalidCredentials, "Неверный email или пароль")
	}

	user, err := s.repo.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			_ = bcrypt.CompareHashAndPassword(dummyPasswordHash, []byte(password))
			return nil, apperr.Unauthenticated(apperr.ReasonInvalidCredentials, "Неверный email или пароль")
		}
		return nil, apperr.Internal("Ошибка поиска пользователя", err)
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)); err != nil {
		return nil, apperr.Unauthenticated(apperr.ReasonInvalidCredentials, "Неверный email или пароль")
	}
	if user.IsBlock {
		return nil, apperr.PermissionDenied(apperr.ReasonUserBlocked, "Пользователь заблокирован")
	}

	if user.TwoFactorMethod != domain.TwoFactorNone {
		challengeID := uuid.NewString()
		ch := repository.TwoFactorChallenge{
			UserID: user.ID,
			Method: user.TwoFactorMethod,
		}
		if user.TwoFactorMethod == domain.TwoFactorEmail {
			code, err := generateNumericCode(6)
			if err != nil {
				return nil, apperr.Internal("Ошибка генерации кода", err)
			}
			ch.CodeHMAC = s.cipher.HMACCode("challenge:"+challengeID, code)
			if err := s.mailer.SendTwoFactorCode(ctx, user.Email, code); err != nil {
				return nil, apperr.Unavailable("Не удалось отправить код подтверждения на почту", err)
			}
		}
		if err := s.store.SaveTwoFactorChallenge(ctx, challengeID, ch, s.opts.VerificationTTL); err != nil {
			return nil, apperr.Internal("Ошибка сохранения 2FA-челленджа", err)
		}
		return &LoginResult{
			TwoFactorRequired: true,
			ChallengeID:       challengeID,
			TwoFactorMethod:   user.TwoFactorMethod,
		}, nil
	}

	_ = s.repo.UpdateLastVisit(ctx, user.ID, time.Now().UTC())
	tokens, err := s.issueSessionTokens(ctx, user, client)
	if err != nil {
		return nil, err
	}
	return &LoginResult{
		User:   user,
		Tokens: tokens,
	}, nil
}

func (s *IdentityService) VerifyTwoFactor(ctx context.Context, challengeID, code string, client domain.ClientMeta) (*domain.User, *domain.AuthTokens, error) {
	challengeID = strings.TrimSpace(challengeID)
	code = strings.TrimSpace(code)
	if challengeID == "" || code == "" {
		return nil, nil, apperr.InvalidArgument(apperr.ReasonInvalidTwoFactorCode, "Укажите challenge_id и код")
	}

	ch, err := s.store.GetTwoFactorChallenge(ctx, challengeID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, nil, apperr.Unauthenticated(apperr.ReasonInvalidTwoFactorCode, "Код истёк или недействителен")
		}
		return nil, nil, apperr.Internal("Ошибка чтения 2FA-челленджа", err)
	}

	user, err := s.repo.GetUserByID(ctx, ch.UserID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, nil, apperr.Unauthenticated(apperr.ReasonUnauthorized, "Пользователь не найден")
		}
		return nil, nil, apperr.Internal("Ошибка загрузки пользователя", err)
	}
	if user.IsBlock {
		return nil, nil, apperr.PermissionDenied(apperr.ReasonUserBlocked, "Пользователь заблокирован")
	}
	if user.TwoFactorMethod != ch.Method {
		_ = s.store.DeleteTwoFactorChallenge(ctx, challengeID)
		return nil, nil, apperr.Unauthenticated(apperr.ReasonInvalidTwoFactorCode, "Настройки двухфакторной аутентификации изменились, выполните вход заново")
	}

	switch ch.Method {
	case domain.TwoFactorEmail:
		expected := s.cipher.HMACCode("challenge:"+challengeID, code)
		if !crypto.EqualHMAC(expected, ch.CodeHMAC) {
			return nil, nil, s.handleFailed2FAChallenge(ctx, challengeID, "Неверный код подтверждения")
		}
	case domain.TwoFactorTOTP:
		if user.TOTPSecretEnc == nil || *user.TOTPSecretEnc == "" {
			return nil, nil, apperr.Internal("Отсутствует TOTP-секрет пользователя", nil)
		}
		secret, err := s.cipher.Decrypt(*user.TOTPSecretEnc, user.ID)
		if err != nil {
			return nil, nil, apperr.Internal("Ошибка расшифровки TOTP-секрета", err)
		}
		if !totp.Validate(code, secret) {
			return nil, nil, s.handleFailed2FAChallenge(ctx, challengeID, "Неверный код из приложения")
		}
		fresh, err := s.store.MarkTOTPCodeUsed(ctx, user.ID, code, totpReplayTTL)
		if err != nil {
			return nil, nil, apperr.Internal("Ошибка проверки повтора TOTP-кода", err)
		}
		if !fresh {
			return nil, nil, apperr.Unauthenticated(apperr.ReasonInvalidTwoFactorCode, "Этот код уже был использован, дождитесь следующего")
		}
	default:
		return nil, nil, apperr.Internal("Неподдерживаемый метод 2FA", nil)
	}

	// атомарно списываем challenge до выдачи сессии, чтобы два параллельных запроса не создали две сессии
	consumed, err := s.store.AtomicConsumeChallenge(ctx, challengeID)
	if err != nil {
		return nil, nil, apperr.Internal("Ошибка подтверждения 2FA-челленджа", err)
	}
	if !consumed {
		return nil, nil, apperr.Unauthenticated(apperr.ReasonInvalidTwoFactorCode, "Код истёк или уже был использован")
	}

	_ = s.repo.UpdateLastVisit(ctx, user.ID, time.Now().UTC())
	tokens, err := s.issueSessionTokens(ctx, user, client)
	if err != nil {
		return nil, nil, err
	}
	return user, tokens, nil
}

func (s *IdentityService) handleFailed2FAChallenge(ctx context.Context, challengeID, msg string) error {
	attempts, err := s.store.IncrementTwoFactorAttempts(ctx, "challenge", challengeID, s.opts.VerificationTTL)
	if err != nil {
		logger.FromContext(ctx, s.log).Error("failed to increment 2fa attempts", slog.String("error", err.Error()))
		return apperr.Unavailable("Сервис проверки попыток временно недоступен", err)
	}
	if attempts >= maxTwoFactorAttempts {
		if delErr := s.store.DeleteTwoFactorChallenge(ctx, challengeID); delErr != nil {
			logger.FromContext(ctx, s.log).Warn("failed to delete exhausted 2fa challenge", slog.String("error", delErr.Error()))
		}
		return apperr.RateLimited("Превышено число попыток ввода кода, запросите вход заново")
	}
	return apperr.Unauthenticated(apperr.ReasonInvalidTwoFactorCode, msg)
}

func (s *IdentityService) Refresh(ctx context.Context, rawRefresh string, client domain.ClientMeta) (*domain.User, *domain.AuthTokens, error) {
	if strings.TrimSpace(rawRefresh) == "" {
		return nil, nil, apperr.Unauthenticated(apperr.ReasonUnauthorized, "Refresh-токен отсутствует")
	}

	oldHash := pkgjwt.HashToken(rawRefresh)
	sess, err := s.repo.GetSessionByRefreshHash(ctx, oldHash)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, nil, apperr.Unauthenticated(apperr.ReasonUnauthorized, "Сессия недействительна")
		}
		return nil, nil, apperr.Internal("Ошибка поиска сессии", err)
	}

	if sess.RevokedAt != nil || sess.ExpiresAt.Before(time.Now().UTC()) {
		return nil, nil, apperr.Unauthenticated(apperr.ReasonTokenExpired, "Сессия истекла или была завершена")
	}

	user, err := s.repo.GetUserByID(ctx, sess.UserID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, nil, apperr.Unauthenticated(apperr.ReasonUnauthorized, "Пользователь не найден")
		}
		return nil, nil, apperr.Internal("Ошибка загрузки пользователя", err)
	}
	if user.IsBlock {
		s.revokeAllUserSessionsWithLog(ctx, user.ID, "")
		return nil, nil, apperr.PermissionDenied(apperr.ReasonUserBlocked, "Пользователь заблокирован")
	}

	newRaw, newHash, err := pkgjwt.GenerateRefreshToken()
	if err != nil {
		return nil, nil, apperr.Internal("Ошибка генерации refresh-токена", err)
	}
	// выпускаем access JWT до RotateSession, чтобы при параллельном RevokeAllSessions его iat_ms гарантированно был <= revoked_before_ms
	accessToken, accessExp, err := s.jwtMgr.GenerateAccessToken(user.ID, sess.ID, user.Role)
	if err != nil {
		return nil, nil, apperr.Internal("Ошибка выпуска access-токена", err)
	}
	newRefreshExp := time.Now().UTC().Add(s.opts.RefreshTTL)
	device := useragent.ParseDeviceName(client.UserAgent)

	// CAS-ротация: только если refresh_token_hash всё ещё равен oldHash
	if err := s.repo.RotateSession(ctx, sess.ID, oldHash, newHash, client.IP, client.UserAgent, device, newRefreshExp); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, nil, apperr.Unauthenticated(apperr.ReasonUnauthorized, "Токен уже был обновлён или сессия завершена")
		}
		return nil, nil, apperr.Internal("Ошибка обновления сессии", err)
	}
	_ = s.repo.UpdateLastVisit(ctx, user.ID, time.Now().UTC())

	return user, &domain.AuthTokens{
		AccessToken:      accessToken,
		RefreshToken:     newRaw,
		SessionID:        sess.ID,
		AccessExpiresAt:  accessExp,
		RefreshExpiresAt: newRefreshExp,
	}, nil
}

func (s *IdentityService) Logout(ctx context.Context, userID, sessionID string) error {
	if err := validateUUID(userID, "user_id"); err != nil {
		return err
	}
	if err := validateUUID(sessionID, "session_id"); err != nil {
		return err
	}
	err := s.repo.RevokeSession(ctx, userID, sessionID)
	if err != nil && !errors.Is(err, repository.ErrNotFound) {
		return apperr.Internal("Не удалось завершить сессию", err)
	}
	s.markSessionRevokedWithLog(ctx, sessionID)
	return nil
}

func (s *IdentityService) RequestPasswordReset(ctx context.Context, email string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	if err := validateEmail(email); err != nil {
		return err
	}

	user, err := s.repo.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			// намеренно не раскрываем, зарегистрирован ли email
			return nil
		}
		return apperr.Internal("Ошибка поиска пользователя", err)
	}
	if user.IsBlock {
		return nil
	}

	rawToken, tokenHash, err := pkgjwt.GenerateRefreshToken()
	if err != nil {
		return apperr.Internal("Ошибка генерации токена сброса", err)
	}
	if err := s.store.SavePasswordResetToken(ctx, tokenHash, user.ID, s.opts.VerificationTTL); err != nil {
		return apperr.Internal("Ошибка сохранения токена сброса", err)
	}

	resetLink := strings.TrimRight(s.opts.FrontendURL, "/") + "/reset-password?token=" + rawToken
	if err := s.mailer.SendPasswordReset(ctx, user.Email, resetLink, rawToken); err != nil {
		return apperr.Unavailable("Не удалось отправить письмо для сброса пароля", err)
	}
	return nil
}

func (s *IdentityService) ConfirmPasswordReset(ctx context.Context, rawToken, newPassword string) error {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Укажите токен сброса пароля")
	}
	if err := validatePassword(newPassword); err != nil {
		return err
	}

	userID, err := s.store.ConsumePasswordResetToken(ctx, pkgjwt.HashToken(rawToken))
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return apperr.InvalidArgument(apperr.ReasonTokenExpired, "Ссылка для сброса пароля недействительна или истекла")
		}
		return apperr.Internal("Ошибка проверки токена сброса", err)
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return apperr.Internal("Ошибка хэширования пароля", err)
	}
	if err := s.repo.UpdatePasswordAndRevokeSessions(ctx, userID, string(hash), ""); err != nil {
		return mapRepoErr(err)
	}
	s.markUserSessionsRevokedWithLog(ctx, userID, "")
	s.invalidateUserCacheWithLog(ctx, userID)
	return nil
}

func (s *IdentityService) SetupTOTP(ctx context.Context, userID string) (secret, otpauthURL string, err error) {
	if err := validateUUID(userID, "user_id"); err != nil {
		return "", "", err
	}
	user, err := s.repo.GetUserByID(ctx, userID)
	if err != nil {
		return "", "", mapRepoErr(err)
	}
	if user.TwoFactorMethod != domain.TwoFactorNone {
		return "", "", apperr.Conflict(apperr.ReasonForbidden, "Сначала отключите текущую двухфакторную аутентификацию")
	}

	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      "Notely",
		AccountName: user.Email,
	})
	if err != nil {
		return "", "", apperr.Internal("Ошибка генерации TOTP-ключа", err)
	}

	enc, err := s.cipher.Encrypt(key.Secret(), user.ID)
	if err != nil {
		return "", "", apperr.Internal("Ошибка шифрования TOTP-секрета", err)
	}
	if err := s.store.SavePendingTOTPSecret(ctx, user.ID, enc, s.opts.VerificationTTL); err != nil {
		return "", "", apperr.Internal("Ошибка сохранения TOTP-настройки", err)
	}

	return key.Secret(), key.URL(), nil
}

func (s *IdentityService) EnableTwoFactor(ctx context.Context, userID, method, code string) error {
	if err := validateUUID(userID, "user_id"); err != nil {
		return err
	}
	user, err := s.repo.GetUserByID(ctx, userID)
	if err != nil {
		return mapRepoErr(err)
	}
	if user.TwoFactorMethod != domain.TwoFactorNone {
		return apperr.Conflict(apperr.ReasonForbidden, "Сначала отключите текущую двухфакторную аутентификацию")
	}
	code = strings.TrimSpace(code)

	switch method {
	case domain.TwoFactorTOTP:
		if code == "" {
			return apperr.InvalidArgument(apperr.ReasonInvalidTwoFactorCode, "Введите 6-значный код из приложения")
		}
		secretEnc, err := s.store.GetPendingTOTPSecret(ctx, user.ID)
		if err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return apperr.InvalidArgument(apperr.ReasonTokenExpired, "Сначала запустите настройку TOTP")
			}
			return apperr.Internal("Ошибка чтения TOTP-секрета", err)
		}
		secret, err := s.cipher.Decrypt(secretEnc, user.ID)
		if err != nil {
			return apperr.Internal("Ошибка расшифровки TOTP-секрета", err)
		}
		if !totp.Validate(code, secret) {
			return s.recordFailed2FAAttempt(
				ctx, "totp-enable", user.ID,
				func() { _ = s.store.DeletePendingTOTPSecret(ctx, user.ID) },
				"Неверный TOTP-код",
				"Превышено число попыток, запустите настройку TOTP заново",
			)
		}
		if err := s.repo.UpdateTwoFactor(ctx, user.ID, domain.TwoFactorTOTP, &secretEnc); err != nil {
			return mapRepoErr(err)
		}
		// помечаем использованный при активации код, чтобы его нельзя было переиспользовать при первом входе
		_, _ = s.store.MarkTOTPCodeUsed(ctx, user.ID, code, totpReplayTTL)
		_ = s.store.DeletePendingTOTPSecret(ctx, user.ID)
		return nil

	case domain.TwoFactorEmail:
		if code == "" {
			allowed, err := s.store.AcquireTwoFactorCooldown(ctx, "email-enable", user.ID, twoFactorCooldownTTL)
			if err != nil {
				return apperr.Unavailable("Ошибка проверки лимита отправки кода", err)
			}
			if !allowed {
				return apperr.RateLimited("Подождите немного перед повторной отправкой кода")
			}
			otpCode, err := generateNumericCode(6)
			if err != nil {
				return apperr.Internal("Ошибка генерации кода", err)
			}
			codeHMAC := s.cipher.HMACCode("email-enable:"+user.ID, otpCode)
			if err := s.store.SaveEmailEnableCode(ctx, user.ID, codeHMAC, s.opts.VerificationTTL); err != nil {
				return apperr.Internal("Ошибка сохранения кода подтверждения", err)
			}
			if err := s.mailer.SendTwoFactorCode(ctx, user.Email, otpCode); err != nil {
				return apperr.Unavailable("Не удалось отправить код на почту", err)
			}
			return nil
		}

		expectedHMAC, err := s.store.GetEmailEnableCode(ctx, user.ID)
		if err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return apperr.InvalidArgument(apperr.ReasonTokenExpired, "Сначала запросите код подтверждения на почту")
			}
			return apperr.Internal("Ошибка проверки кода", err)
		}
		actualHMAC := s.cipher.HMACCode("email-enable:"+user.ID, code)
		if !crypto.EqualHMAC(actualHMAC, expectedHMAC) {
			return s.recordFailed2FAAttempt(
				ctx, "email-enable", user.ID,
				func() { _ = s.store.DeleteEmailEnableCode(ctx, user.ID) },
				"Неверный код подтверждения",
				"Превышено число попыток, запросите новый код",
			)
		}
		if err := s.repo.UpdateTwoFactor(ctx, user.ID, domain.TwoFactorEmail, nil); err != nil {
			return mapRepoErr(err)
		}
		_ = s.store.DeleteEmailEnableCode(ctx, user.ID)
		return nil

	default:
		return apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный метод 2FA")
	}
}

// DisableTwoFactor требует текущий пароль и подтверждение текущим методом 2FA.
// Для email 2FA при пустом code отправляет одноразовый код на почту и возвращает codeSent=true.
func (s *IdentityService) DisableTwoFactor(ctx context.Context, userID, password, code string) (bool, error) {
	if err := validateUUID(userID, "user_id"); err != nil {
		return false, err
	}
	user, err := s.repo.GetUserByID(ctx, userID)
	if err != nil {
		return false, mapRepoErr(err)
	}
	if user.TwoFactorMethod == domain.TwoFactorNone {
		return false, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Двухфакторная аутентификация не включена")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)); err != nil {
		return false, apperr.Unauthenticated(apperr.ReasonInvalidCredentials, "Неверный пароль")
	}

	code = strings.TrimSpace(code)
	switch user.TwoFactorMethod {
	case domain.TwoFactorTOTP:
		if code == "" {
			return false, apperr.InvalidArgument(apperr.ReasonInvalidTwoFactorCode, "Введите 6-значный код из приложения для отключения 2FA")
		}
		if user.TOTPSecretEnc == nil || *user.TOTPSecretEnc == "" {
			return false, apperr.Internal("Отсутствует TOTP-секрет пользователя", nil)
		}
		secret, err := s.cipher.Decrypt(*user.TOTPSecretEnc, user.ID)
		if err != nil {
			return false, apperr.Internal("Ошибка расшифровки TOTP-секрета", err)
		}
		if !totp.Validate(code, secret) {
			return false, s.recordFailed2FAAttempt(
				ctx, "totp-disable", user.ID,
				nil,
				"Неверный код из приложения",
				"Превышено число попыток ввода кода, повторите позже",
			)
		}
		fresh, err := s.store.MarkTOTPCodeUsed(ctx, user.ID, code, totpReplayTTL)
		if err != nil {
			return false, apperr.Internal("Ошибка проверки повтора TOTP-кода", err)
		}
		if !fresh {
			return false, apperr.InvalidArgument(apperr.ReasonInvalidTwoFactorCode, "Этот код уже был использован, дождитесь следующего")
		}

	case domain.TwoFactorEmail:
		if code == "" {
			allowed, err := s.store.AcquireTwoFactorCooldown(ctx, "email-disable", user.ID, twoFactorCooldownTTL)
			if err != nil {
				return false, apperr.Unavailable("Ошибка проверки лимита отправки кода", err)
			}
			if !allowed {
				return false, apperr.RateLimited("Подождите немного перед повторной отправкой кода")
			}
			otpCode, err := generateNumericCode(6)
			if err != nil {
				return false, apperr.Internal("Ошибка генерации кода", err)
			}
			codeHMAC := s.cipher.HMACCode("email-disable:"+user.ID, otpCode)
			if err := s.store.SaveEmailDisableCode(ctx, user.ID, codeHMAC, s.opts.VerificationTTL); err != nil {
				return false, apperr.Internal("Ошибка сохранения кода подтверждения", err)
			}
			if err := s.mailer.SendTwoFactorCode(ctx, user.Email, otpCode); err != nil {
				return false, apperr.Unavailable("Не удалось отправить код на почту", err)
			}
			return true, nil
		}

		expectedHMAC, err := s.store.GetEmailDisableCode(ctx, user.ID)
		if err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return false, apperr.InvalidArgument(apperr.ReasonTokenExpired, "Сначала запросите код подтверждения на почту")
			}
			return false, apperr.Internal("Ошибка проверки кода", err)
		}
		actualHMAC := s.cipher.HMACCode("email-disable:"+user.ID, code)
		if !crypto.EqualHMAC(actualHMAC, expectedHMAC) {
			return false, s.recordFailed2FAAttempt(
				ctx, "email-disable", user.ID,
				func() { _ = s.store.DeleteEmailDisableCode(ctx, user.ID) },
				"Неверный код подтверждения",
				"Превышено число попыток, запросите новый код",
			)
		}
		_ = s.store.DeleteEmailDisableCode(ctx, user.ID)
	}

	if err := s.repo.UpdateTwoFactor(ctx, user.ID, domain.TwoFactorNone, nil); err != nil {
		return false, mapRepoErr(err)
	}
	return false, nil
}

func (s *IdentityService) recordFailed2FAAttempt(ctx context.Context, scope, id string, onExceed func(), invalidMsg, exceedMsg string) error {
	attempts, err := s.store.IncrementTwoFactorAttempts(ctx, scope, id, s.opts.VerificationTTL)
	if err != nil {
		logger.FromContext(ctx, s.log).Error("failed to increment 2fa attempts",
			slog.String("scope", scope),
			slog.String("error", err.Error()),
		)
		return apperr.Unavailable("Сервис проверки попыток временно недоступен", err)
	}
	if attempts >= maxTwoFactorAttempts {
		if onExceed != nil {
			onExceed()
		}
		return apperr.RateLimited(exceedMsg)
	}
	return apperr.InvalidArgument(apperr.ReasonInvalidTwoFactorCode, invalidMsg)
}

func (s *IdentityService) ListSessions(ctx context.Context, userID string) ([]domain.Session, error) {
	if err := validateUUID(userID, "user_id"); err != nil {
		return nil, err
	}
	sessions, err := s.repo.ListActiveSessions(ctx, userID)
	if err != nil {
		return nil, apperr.Internal("Не удалось получить список сессий", err)
	}
	return sessions, nil
}

func (s *IdentityService) RevokeSession(ctx context.Context, userID, sessionID string) error {
	if err := validateUUID(userID, "user_id"); err != nil {
		return err
	}
	if err := validateUUID(sessionID, "session_id"); err != nil {
		return err
	}
	if err := s.repo.RevokeSession(ctx, userID, sessionID); err != nil {
		return mapRepoErr(err)
	}
	s.markSessionRevokedWithLog(ctx, sessionID)
	return nil
}

func (s *IdentityService) RevokeOtherSessions(ctx context.Context, userID, currentSessionID string) error {
	if err := validateUUID(userID, "user_id"); err != nil {
		return err
	}
	if err := validateUUID(currentSessionID, "current_session_id"); err != nil {
		return err
	}
	if err := s.repo.RevokeOtherSessions(ctx, userID, currentSessionID); err != nil {
		return apperr.Internal("Не удалось завершить остальные сессии", err)
	}
	s.markUserSessionsRevokedWithLog(ctx, userID, currentSessionID)
	return nil
}

func (s *IdentityService) RevokeAllSessions(ctx context.Context, userID string) error {
	if err := validateUUID(userID, "user_id"); err != nil {
		return err
	}
	if err := s.repo.RevokeAllSessions(ctx, userID); err != nil {
		return apperr.Internal("Не удалось завершить все сессии", err)
	}
	s.markUserSessionsRevokedWithLog(ctx, userID, "")
	return nil
}

func (s *IdentityService) GetProfile(ctx context.Context, userID string) (*domain.User, error) {
	if err := validateUUID(userID, "user_id"); err != nil {
		return nil, err
	}
	user, err := s.repo.GetUserByID(ctx, userID)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	return user, nil
}

type UpdateProfileInput struct {
	UserID        string
	Name          *string
	Description   *string
	AvatarURL     *string
	AvatarMediaID *string
}

func (s *IdentityService) UpdateProfile(ctx context.Context, in UpdateProfileInput) (*domain.User, *string, error) {
	if err := validateUUID(in.UserID, "user_id"); err != nil {
		return nil, nil, err
	}

	var patch domain.ProfilePatch
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if err := validateName(name); err != nil {
			return nil, nil, err
		}
		patch.Name = &name
	}
	if in.Description != nil {
		desc := strings.TrimSpace(*in.Description)
		if err := validateDescription(desc); err != nil {
			return nil, nil, err
		}
		patch.SetDesc = true
		if desc != "" {
			patch.Description = &desc
		}
	}
	if in.AvatarURL != nil {
		av := strings.TrimSpace(*in.AvatarURL)
		patch.SetAvatar = true
		if av != "" {
			if err := validateAvatarURL(av); err != nil {
				return nil, nil, err
			}
			patch.AvatarURL = &av
			if in.AvatarMediaID != nil {
				mid := strings.TrimSpace(*in.AvatarMediaID)
				if mid != "" {
					if err := validateUUID(mid, "avatar_media_id"); err != nil {
						return nil, nil, err
					}
					patch.AvatarMediaID = &mid
				}
			}
		} else if in.AvatarMediaID != nil && strings.TrimSpace(*in.AvatarMediaID) != "" {
			return nil, nil, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Нельзя указать avatar_media_id при очистке avatar_url")
		}
	}

	updated, prevMediaID, err := s.repo.UpdateProfile(ctx, in.UserID, patch)
	if err != nil {
		return nil, nil, mapRepoErr(err)
	}
	s.invalidateUserCacheWithLog(ctx, in.UserID)
	return updated, prevMediaID, nil
}

func (s *IdentityService) ChangeEmail(ctx context.Context, userID, newEmail, currentPassword string) (*domain.User, error) {
	if err := validateUUID(userID, "user_id"); err != nil {
		return nil, err
	}
	newEmail = strings.ToLower(strings.TrimSpace(newEmail))
	if err := validateEmail(newEmail); err != nil {
		return nil, err
	}
	user, err := s.repo.GetUserByID(ctx, userID)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(currentPassword)); err != nil {
		return nil, apperr.Unauthenticated(apperr.ReasonInvalidCredentials, "Неверный текущий пароль")
	}

	updated, err := s.repo.UpdateEmail(ctx, user.ID, newEmail)
	if err != nil {
		if errors.Is(err, repository.ErrAlreadyExists) {
			return nil, apperr.Conflict(apperr.ReasonAlreadyExists, "Этот email уже занят")
		}
		return nil, mapRepoErr(err)
	}
	s.invalidateUserCacheWithLog(ctx, user.ID)
	return updated, nil
}

func (s *IdentityService) ChangePassword(ctx context.Context, userID, currentPassword, newPassword, currentSessionID string) error {
	if err := validateUUID(userID, "user_id"); err != nil {
		return err
	}
	currentSessionID = strings.TrimSpace(currentSessionID)
	if currentSessionID != "" {
		if err := validateUUID(currentSessionID, "current_session_id"); err != nil {
			return err
		}
	}
	if err := validatePassword(newPassword); err != nil {
		return err
	}
	user, err := s.repo.GetUserByID(ctx, userID)
	if err != nil {
		return mapRepoErr(err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(currentPassword)); err != nil {
		return apperr.Unauthenticated(apperr.ReasonInvalidCredentials, "Неверный текущий пароль")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return apperr.Internal("Ошибка хэширования пароля", err)
	}
	if err := s.repo.UpdatePasswordAndRevokeSessions(ctx, user.ID, string(hash), currentSessionID); err != nil {
		return mapRepoErr(err)
	}
	s.markUserSessionsRevokedWithLog(ctx, user.ID, currentSessionID)
	return nil
}

func (s *IdentityService) DeleteAccount(ctx context.Context, userID, password string) error {
	if err := validateUUID(userID, "user_id"); err != nil {
		return err
	}
	user, err := s.repo.GetUserByID(ctx, userID)
	if err != nil {
		return mapRepoErr(err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)); err != nil {
		return apperr.Unauthenticated(apperr.ReasonInvalidCredentials, "Неверный пароль")
	}
	return s.deleteUserAndPublish(ctx, user.ID)
}

func (s *IdentityService) ListUsers(ctx context.Context, f domain.ListUsersFilter) ([]domain.User, int64, error) {
	users, total, err := s.repo.ListUsers(ctx, f)
	if err != nil {
		return nil, 0, apperr.Internal("Не удалось получить список пользователей", err)
	}
	return users, total, nil
}

func (s *IdentityService) GetUserByID(ctx context.Context, userID string) (*domain.User, error) {
	if err := validateUUID(userID, "user_id"); err != nil {
		return nil, err
	}
	user, err := s.repo.GetUserByID(ctx, userID)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	return user, nil
}

func (s *IdentityService) AdminCreateUser(ctx context.Context, name, email, password, role string) (*domain.User, error) {
	name = strings.TrimSpace(name)
	email = strings.ToLower(strings.TrimSpace(email))
	if err := validateName(name); err != nil {
		return nil, err
	}
	if err := validateEmail(email); err != nil {
		return nil, err
	}
	if err := validatePassword(password); err != nil {
		return nil, err
	}

	role = strings.ToLower(strings.TrimSpace(role))
	if role == "" {
		role = domain.RoleUser
	}
	if err := validateRole(role); err != nil {
		return nil, err
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, apperr.Internal("Ошибка хэширования пароля", err)
	}
	user, err := s.repo.CreateUser(ctx, name, email, string(hash), role)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	return user, nil
}

type AdminUpdateUserInput struct {
	UserID      string
	Name        *string
	Email       *string
	Description *string
	Role        *string
	IsBlock     *bool
}

func (s *IdentityService) AdminUpdateUser(ctx context.Context, in AdminUpdateUserInput) (*domain.User, error) {
	if err := validateUUID(in.UserID, "user_id"); err != nil {
		return nil, err
	}

	var patch domain.AdminUserPatch
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if err := validateName(name); err != nil {
			return nil, err
		}
		patch.Name = &name
	}
	if in.Email != nil {
		email := strings.ToLower(strings.TrimSpace(*in.Email))
		if err := validateEmail(email); err != nil {
			return nil, err
		}
		patch.Email = &email
	}
	if in.Description != nil {
		desc := strings.TrimSpace(*in.Description)
		if err := validateDescription(desc); err != nil {
			return nil, err
		}
		patch.SetDesc = true
		if desc != "" {
			patch.Description = &desc
		}
	}
	if in.Role != nil && strings.TrimSpace(*in.Role) != "" {
		role := strings.ToLower(strings.TrimSpace(*in.Role))
		if err := validateRole(role); err != nil {
			return nil, err
		}
		patch.Role = &role
	}
	if in.IsBlock != nil {
		patch.IsBlock = in.IsBlock
	}

	updated, err := s.repo.AdminUpdateUser(ctx, in.UserID, patch)
	if err != nil {
		return nil, mapRepoErr(err)
	}

	if in.IsBlock != nil && *in.IsBlock {
		s.markUserSessionsRevokedWithLog(ctx, updated.ID, "")
	}
	s.invalidateUserCacheWithLog(ctx, updated.ID)
	return updated, nil
}

func (s *IdentityService) AdminSetUserBlock(ctx context.Context, userID string, isBlock bool) (*domain.User, error) {
	return s.AdminUpdateUser(ctx, AdminUpdateUserInput{
		UserID:  userID,
		IsBlock: &isBlock,
	})
}

func (s *IdentityService) AdminDeleteUser(ctx context.Context, userID string) error {
	if err := validateUUID(userID, "user_id"); err != nil {
		return err
	}
	return s.deleteUserAndPublish(ctx, userID)
}

func (s *IdentityService) GetUsersByIDs(ctx context.Context, ids []string) (map[string]domain.UserSummary, error) {
	validIDs := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, err := uuid.Parse(id); err == nil {
			validIDs = append(validIDs, id)
		}
	}
	users, err := s.repo.GetUsersByIDs(ctx, validIDs)
	if err != nil {
		return nil, apperr.Internal("Не удалось получить профили пользователей", err)
	}
	return users, nil
}

func (s *IdentityService) CheckUserAccess(ctx context.Context, userID, sessionID string) (*domain.UserAccess, error) {
	if err := validateUUID(userID, "user_id"); err != nil {
		return nil, err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID != "" {
		if err := validateUUID(sessionID, "session_id"); err != nil {
			return nil, err
		}
	}
	access, err := s.repo.CheckUserAccess(ctx, userID, sessionID)
	if err != nil {
		return nil, apperr.Internal("Не удалось проверить права пользователя", err)
	}
	return access, nil
}

func (s *IdentityService) deleteUserAndPublish(ctx context.Context, userID string) error {
	if err := s.repo.DeleteUser(ctx, userID); err != nil {
		return mapRepoErr(err)
	}
	s.markUserSessionsRevokedWithLog(ctx, userID, "")
	s.invalidateUserCacheWithLog(ctx, userID)

	// TODO(tech-debt): перевести публикацию user.deleted на transactional outbox для гарантии доставки при отказе kafka
	if s.publisher != nil {
		env := kafka.NewEnvelope(
			kafka.TopicUserDeleted,
			logger.RequestIDFromContext(ctx),
			kafka.UserDeletedPayload{UserID: userID},
		)
		if err := s.publisher.Publish(ctx, kafka.TopicUserDeleted, userID, env); err != nil {
			logger.FromContext(ctx, s.log).Error("failed to publish user.deleted event",
				slog.String("user_id", userID),
				slog.String("error", err.Error()),
			)
		}
	}
	return nil
}

func (s *IdentityService) issueSessionTokens(ctx context.Context, user *domain.User, client domain.ClientMeta) (*domain.AuthTokens, error) {
	rawRefresh, refreshHash, err := pkgjwt.GenerateRefreshToken()
	if err != nil {
		return nil, apperr.Internal("Ошибка генерации refresh-токена", err)
	}

	refreshExp := time.Now().UTC().Add(s.opts.RefreshTTL)
	sess, err := s.repo.CreateSession(ctx, &domain.Session{
		UserID:           user.ID,
		RefreshTokenHash: refreshHash,
		IP:               client.IP,
		UserAgent:        client.UserAgent,
		DeviceName:       useragent.ParseDeviceName(client.UserAgent),
		ExpiresAt:        refreshExp,
	})
	if err != nil {
		return nil, apperr.Internal("Не удалось создать сессию", err)
	}

	accessToken, accessExp, err := s.jwtMgr.GenerateAccessToken(user.ID, sess.ID, user.Role)
	if err != nil {
		return nil, apperr.Internal("Ошибка выпуска access-токена", err)
	}

	return &domain.AuthTokens{
		AccessToken:      accessToken,
		RefreshToken:     rawRefresh,
		SessionID:        sess.ID,
		AccessExpiresAt:  accessExp,
		RefreshExpiresAt: refreshExp,
	}, nil
}

func (s *IdentityService) invalidateUserCacheWithLog(ctx context.Context, userID string) {
	if err := s.store.InvalidateUserCache(ctx, userID); err != nil {
		logger.FromContext(ctx, s.log).Warn("failed to invalidate user cache",
			slog.String("user_id", userID),
			slog.String("error", err.Error()),
		)
	}
}

func (s *IdentityService) markSessionRevokedWithLog(ctx context.Context, sessionID string) {
	if err := s.store.MarkSessionRevoked(ctx, sessionID, s.opts.AccessTTL+5*time.Second); err != nil {
		logger.FromContext(ctx, s.log).Warn("failed to mark session revoked in redis",
			slog.String("session_id", sessionID),
			slog.String("error", err.Error()),
		)
	}
}

func (s *IdentityService) markUserSessionsRevokedWithLog(ctx context.Context, userID, keepSessionID string) {
	if err := s.store.MarkUserSessionsRevoked(ctx, userID, keepSessionID, s.opts.AccessTTL+5*time.Second); err != nil {
		logger.FromContext(ctx, s.log).Warn("failed to mark user sessions revoked in redis",
			slog.String("user_id", userID),
			slog.String("error", err.Error()),
		)
	}
}

func (s *IdentityService) revokeAllUserSessionsWithLog(ctx context.Context, userID, keepSessionID string) {
	if err := s.repo.RevokeAllSessions(ctx, userID); err != nil {
		logger.FromContext(ctx, s.log).Error("failed to revoke all user sessions",
			slog.String("user_id", userID),
			slog.String("error", err.Error()),
		)
	}
	s.markUserSessionsRevokedWithLog(ctx, userID, keepSessionID)
}

func validateUUID(val, field string) error {
	if _, err := uuid.Parse(val); err != nil {
		return apperr.InvalidArgument(apperr.ReasonInvalidArgument, fmt.Sprintf("Некорректный UUID в поле %s", field))
	}
	return nil
}

func validateRole(role string) error {
	if role != domain.RoleUser && role != domain.RoleAdmin {
		return apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Роль должна быть user или admin")
	}
	return nil
}

func validateName(name string) error {
	if len([]rune(name)) < 2 || len([]rune(name)) > 64 {
		return apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Имя должно быть от 2 до 64 символов")
	}
	return nil
}

func validateEmail(email string) error {
	if email == "" || len(email) > 254 || strings.ContainsAny(email, "\r\n") {
		return apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный формат email")
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный формат email")
	}
	parts := strings.Split(email, "@")
	if len(parts) != 2 || !strings.Contains(parts[1], ".") || strings.HasPrefix(parts[1], ".") || strings.HasSuffix(parts[1], ".") {
		return apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный формат email")
	}
	return nil
}

// validatePassword допускает только 8-24 ASCII-символа: латиница, цифры и фиксированный набор спецсимволов.
func validatePassword(password string) error {
	if len(password) < 8 || len(password) > 24 {
		return apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Пароль должен содержать от 8 до 24 символов")
	}
	for _, r := range password {
		isLatin := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		isDigit := r >= '0' && r <= '9'
		isAllowedSym := strings.ContainsRune(allowedPasswordSyms, r)
		if !isLatin && !isDigit && !isAllowedSym {
			return apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Пароль может содержать только латинские буквы, цифры и спецсимволы "+allowedPasswordSyms)
		}
	}
	return nil
}

func validateDescription(desc string) error {
	if len([]rune(desc)) > maxDescriptionRunes {
		return apperr.InvalidArgument(apperr.ReasonInvalidArgument, fmt.Sprintf("Описание не должно превышать %d символов", maxDescriptionRunes))
	}
	return nil
}

func validateAvatarURL(raw string) error {
	if len(raw) > maxAvatarURLLen || strings.ContainsAny(raw, "\r\n") {
		return apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный URL аватара")
	}
	if strings.HasPrefix(raw, "/media/") || strings.HasPrefix(raw, "/img/avatars/") {
		if strings.Contains(raw, "..") {
			return apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный путь аватара")
		}
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return apperr.InvalidArgument(apperr.ReasonInvalidArgument, "URL аватара должен начинаться с /media/, /img/avatars/ или https://")
	}
	return nil
}

func generateNumericCode(digits int) (string, error) {
	var b strings.Builder
	max := big.NewInt(10)
	for i := 0; i < digits; i++ {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", fmt.Errorf("rand int: %w", err)
		}
		b.WriteByte(byte('0' + n.Int64()))
	}
	return b.String(), nil
}

func mapRepoErr(err error) error {
	switch {
	case errors.Is(err, repository.ErrNotFound):
		return apperr.NotFound(apperr.ReasonNotFound, "Запись не найдена")
	case errors.Is(err, repository.ErrAlreadyExists):
		return apperr.Conflict(apperr.ReasonAlreadyExists, "Запись уже существует")
	default:
		return apperr.Internal("Внутренняя ошибка сервера", err)
	}
}
