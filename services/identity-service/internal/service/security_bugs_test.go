package service

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltira/notely/pkg/apperr"
	"github.com/maltira/notely/services/identity-service/internal/domain"
	"github.com/pquerna/otp/totp"
)

func TestBug_PasswordOverLimitReturnsBadRequestNotInternal(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _, _ := newTestService(t)
	meta := domain.ClientMeta{IP: "127.0.0.1", UserAgent: "curl/8.0"}

	// 80 символов раньше проходили validatePassword, но падали с 500 внутри bcrypt
	_, _, err := svc.Register(ctx, "Alice", "longpass@example.com", strings.Repeat("a", 80), meta)
	if err == nil {
		t.Fatal("expected validation error for >24 char password")
	}
	appErr := apperr.FromGRPC(apperr.ToGRPC(err))
	if appErr.HTTPStatus != 400 {
		t.Fatalf("expected 400 Bad Request, got %d (%s)", appErr.HTTPStatus, appErr.Message)
	}

	// кириллица, пробелы, длина > 24 и недопустимые символы отклоняются с 400
	for _, badPass := range []string{"пароль1234", "pass word123", strings.Repeat("a", 25), "pass<>\"'123"} {
		_, _, err := svc.Register(ctx, "Alice", "badpass@example.com", badPass, meta)
		if err == nil {
			t.Fatalf("expected validation error for password %q", badPass)
		}
		if apperr.FromGRPC(apperr.ToGRPC(err)).HTTPStatus != 400 {
			t.Fatalf("expected 400 for password %q", badPass)
		}
	}

	// допустимые 24 ASCII-символа со спецсимволами из разрешённого набора проходят
	if _, _, err := svc.Register(ctx, "ValidUser", "valid24@example.com", "Abc123!@#$-_=+[]{}.,?/:;", meta); err != nil {
		t.Fatalf("expected valid 24-char ASCII password to succeed, got %v", err)
	}
}

func TestBug_ConcurrentRefreshOnlyOneSucceeds(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _, _ := newTestService(t)
	meta := domain.ClientMeta{IP: "127.0.0.1", UserAgent: "curl/8.0"}

	_, tokens, err := svc.Register(ctx, "Bob", "race@example.com", "password123", meta)
	if err != nil {
		t.Fatal(err)
	}

	// два одновременных refresh с одним токеном: только один должен пройти
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, _, errs[idx] = svc.Refresh(ctx, tokens.RefreshToken, meta)
		}(i)
	}
	wg.Wait()

	succeeded := 0
	for _, e := range errs {
		if e == nil {
			succeeded++
		}
	}
	if succeeded != 1 {
		t.Fatalf("expected exactly 1 concurrent refresh to succeed, got %d (errs=%v)", succeeded, errs)
	}
}

func TestBug_ConcurrentVerifyTwoFactorOnlyOneSucceeds(t *testing.T) {
	ctx := context.Background()
	svc, _, _, mail, _ := newTestService(t)
	meta := domain.ClientMeta{IP: "127.0.0.1", UserAgent: "curl/8.0"}

	user, _, err := svc.Register(ctx, "Eve", "eve@example.com", "Password#1", meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.EnableTwoFactor(ctx, user.ID, domain.TwoFactorEmail, ""); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnableTwoFactor(ctx, user.ID, domain.TwoFactorEmail, mail.lastCode); err != nil {
		t.Fatal(err)
	}

	res, err := svc.Login(ctx, "eve@example.com", "Password#1", meta)
	if err != nil || !res.TwoFactorRequired {
		t.Fatalf("expected 2FA challenge, got %+v err=%v", res, err)
	}
	code := mail.lastCode

	// два одновременных VerifyTwoFactor на один challenge: списать должен ровно один
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, _, errs[idx] = svc.VerifyTwoFactor(ctx, res.ChallengeID, code, meta)
		}(i)
	}
	wg.Wait()

	succeeded := 0
	for _, e := range errs {
		if e == nil {
			succeeded++
		}
	}
	if succeeded != 1 {
		t.Fatalf("expected exactly 1 concurrent VerifyTwoFactor to succeed, got %d (errs=%v)", succeeded, errs)
	}
}

func TestBug_TwoFactorBruteForceAndTOTPReplayBlocked(t *testing.T) {
	ctx := context.Background()
	svc, _, store, _, _ := newTestService(t)
	meta := domain.ClientMeta{IP: "127.0.0.1", UserAgent: "curl/8.0"}

	user, _, err := svc.Register(ctx, "Carol", "carol@example.com", "password123", meta)
	if err != nil {
		t.Fatal(err)
	}
	secret, _, err := svc.SetupTOTP(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	code, err := totp.GenerateCode(secret, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.EnableTwoFactor(ctx, user.ID, domain.TwoFactorTOTP, code); err != nil {
		t.Fatal(err)
	}

	// 1. Повторное использование того же TOTP-кода сразу после EnableTwoFactor отклоняется
	res, err := svc.Login(ctx, "carol@example.com", "password123", meta)
	if err != nil || !res.TwoFactorRequired {
		t.Fatalf("expected 2FA challenge, got res=%+v err=%v", res, err)
	}
	if _, _, err := svc.VerifyTwoFactor(ctx, res.ChallengeID, code, meta); err == nil {
		t.Fatal("expected TOTP replay with same code to be rejected")
	}

	// 2. После 5 неверных попыток challenge сгорает с 429 RATE_LIMITED
	res2, err := svc.Login(ctx, "carol@example.com", "password123", meta)
	if err != nil {
		t.Fatal(err)
	}
	var lastErr error
	for i := 0; i < 5; i++ {
		_, _, lastErr = svc.VerifyTwoFactor(ctx, res2.ChallengeID, "000000", meta)
	}
	if lastErr == nil {
		t.Fatal("expected error on 5th failed attempt")
	}
	if ae := apperr.FromGRPC(apperr.ToGRPC(lastErr)); ae.Reason != apperr.ReasonRateLimited {
		t.Fatalf("expected RATE_LIMITED on 5th attempt, got %s (%d)", ae.Reason, ae.HTTPStatus)
	}
	// challenge удалён из хранилища и 6-я попытка отклоняется без проверки кода
	if _, chErr := store.GetTwoFactorChallenge(ctx, res2.ChallengeID); chErr == nil {
		t.Fatal("expected challenge to be deleted from store after 5 failed attempts")
	}
	_, _, err = svc.VerifyTwoFactor(ctx, res2.ChallengeID, "111111", meta)
	if err == nil {
		t.Fatal("expected error after challenge burn")
	}
	if ae := apperr.FromGRPC(apperr.ToGRPC(err)); ae.HTTPStatus != 401 || ae.Message != "Код истёк или недействителен" {
		t.Fatalf("expected 401 expired challenge message after burn, got %d %q", ae.HTTPStatus, ae.Message)
	}

	// 3. 5 неверных попыток DisableTwoFactor дают 429 RATE_LIMITED
	var disErr error
	for i := 0; i < 5; i++ {
		_, disErr = svc.DisableTwoFactor(ctx, user.ID, "password123", "000000")
	}
	if disErr == nil || apperr.FromGRPC(apperr.ToGRPC(disErr)).Reason != apperr.ReasonRateLimited {
		t.Fatalf("expected RATE_LIMITED after 5 wrong DisableTwoFactor codes, got %v", disErr)
	}
}

func TestBug_VerifyTwoFactorRejectsMethodMismatch(t *testing.T) {
	ctx := context.Background()
	svc, repo, _, mail, _ := newTestService(t)
	meta := domain.ClientMeta{IP: "127.0.0.1", UserAgent: "curl/8.0"}

	user, _, err := svc.Register(ctx, "Frank", "frank@example.com", "Password#1", meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.EnableTwoFactor(ctx, user.ID, domain.TwoFactorEmail, ""); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnableTwoFactor(ctx, user.ID, domain.TwoFactorEmail, mail.lastCode); err != nil {
		t.Fatal(err)
	}
	res, err := svc.Login(ctx, "frank@example.com", "Password#1", meta)
	if err != nil || !res.TwoFactorRequired {
		t.Fatal(err)
	}
	code := mail.lastCode

	// пока challenge активен, 2FA у пользователя отключили
	if err := repo.UpdateTwoFactor(ctx, user.ID, domain.TwoFactorNone, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifyTwoFactor(ctx, res.ChallengeID, code, meta); err == nil {
		t.Fatal("expected VerifyTwoFactor to reject challenge when user 2FA method changed")
	}
}

func TestBug_NoLostUpdateAndStrictValidation(t *testing.T) {
	ctx := context.Background()
	svc, _, store, _, _ := newTestService(t)
	meta := domain.ClientMeta{IP: "127.0.0.1", UserAgent: "curl/8.0"}

	user, tokens, err := svc.Register(ctx, "Dave", "dave@example.com", "Password#1", meta)
	if err != nil {
		t.Fatal(err)
	}

	// 1. UpdateProfile + AdminSetUserBlock не перезаписывают поля друг друга
	newName := "Dave Updated"
	if _, _, err := svc.UpdateProfile(ctx, UpdateProfileInput{UserID: user.ID, Name: &newName}); err != nil {
		t.Fatalf("UpdateProfile failed: %v", err)
	}
	blocked, err := svc.AdminSetUserBlock(ctx, user.ID, true)
	if err != nil {
		t.Fatalf("AdminSetUserBlock failed: %v", err)
	}
	if blocked.Name != "Dave Updated" || !blocked.IsBlock {
		t.Fatalf("unexpected lost update state: name=%q is_block=%v", blocked.Name, blocked.IsBlock)
	}

	// 2. Поиск с SearchEmail=false не позволяет перебирать email-адреса
	foundPublic, _, err := svc.ListUsers(ctx, domain.ListUsersFilter{Search: "dave@example.com", SearchEmail: false})
	if err != nil {
		t.Fatal(err)
	}
	if len(foundPublic) != 0 {
		t.Fatalf("expected 0 results when SearchEmail=false for email query, got %d", len(foundPublic))
	}
	foundAdmin, _, err := svc.ListUsers(ctx, domain.ListUsersFilter{Search: "dave@example.com", SearchEmail: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(foundAdmin) != 1 {
		t.Fatalf("expected 1 result when SearchEmail=true, got %d", len(foundAdmin))
	}

	// 3. Невалидный UUID возвращает 400
	if _, err := svc.GetUserByID(ctx, "not-a-uuid"); err == nil {
		t.Fatal("expected error for invalid UUID")
	} else if ae := apperr.FromGRPC(apperr.ToGRPC(err)); ae.HTTPStatus != 400 {
		t.Fatalf("expected 400 for invalid UUID, got %d", ae.HTTPStatus)
	}

	// 4. Невалидный email с display-name отклоняется
	if _, _, err := svc.Register(ctx, "Evil", "Alice <alice@example.com>", "Password#1", meta); err == nil {
		t.Fatal("expected error for email with display name")
	}

	// 5. XSS в avatar_url, несогласованный avatar_media_id при пустом avatar_url и description > 500 -> 400
	badURL := "javascript:alert(1)"
	if _, _, err := svc.UpdateProfile(ctx, UpdateProfileInput{UserID: user.ID, AvatarURL: &badURL}); err == nil {
		t.Fatal("expected error for javascript: avatar_url")
	}
	emptyURL := ""
	mid := uuid.NewString()
	if _, _, err := svc.UpdateProfile(ctx, UpdateProfileInput{UserID: user.ID, AvatarURL: &emptyURL, AvatarMediaID: &mid}); err == nil {
		t.Fatal("expected error when avatar_url is empty but avatar_media_id is set")
	}
	longDesc := strings.Repeat("ж", 501)
	if _, _, err := svc.UpdateProfile(ctx, UpdateProfileInput{UserID: user.ID, Description: &longDesc}); err == nil {
		t.Fatal("expected error for description > 500 runes")
	}

	// 6. Невалидная роль отклоняется в AdminUpdateUser
	badRole := "superadmin"
	if _, err := svc.AdminUpdateUser(ctx, AdminUpdateUserInput{UserID: user.ID, Role: &badRole}); err == nil {
		t.Fatal("expected error when assigning invalid role")
	}

	// 7. Logout помечает сессию отозванной в Redis
	if err := svc.Logout(ctx, user.ID, tokens.SessionID); err != nil {
		t.Fatalf("Logout failed: %v", err)
	}
	if len(store.revokedSessions) == 0 || store.revokedSessions[0] != tokens.SessionID {
		t.Fatalf("expected session %s in revokedSessions, got %v", tokens.SessionID, store.revokedSessions)
	}
}
