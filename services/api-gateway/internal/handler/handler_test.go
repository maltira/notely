package handler

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/maltira/notely/pkg/apperr"
	identityv1 "github.com/maltira/notely/proto/gen/go/identity/v1"
	mediav1 "github.com/maltira/notely/proto/gen/go/media/v1"
	notificationv1 "github.com/maltira/notely/proto/gen/go/notification/v1"
	publicationv1 "github.com/maltira/notely/proto/gen/go/publication/v1"
	subscriptionv1 "github.com/maltira/notely/proto/gen/go/subscription/v1"
	"github.com/maltira/notely/services/api-gateway/internal/cache"
	"github.com/maltira/notely/services/api-gateway/internal/middleware"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakeIdentityClient struct {
	identityv1.IdentityServiceClient
	refreshErr      error
	blockResp       *identityv1.AdminSetUserBlockResponse
	enable2FAFn     func(req *identityv1.EnableTwoFactorRequest) error
	disable2FAFn    func(req *identityv1.DisableTwoFactorRequest) (*identityv1.DisableTwoFactorResponse, error)
	updateProfileFn func(req *identityv1.UpdateProfileRequest) (*identityv1.UpdateProfileResponse, error)
}

func (f *fakeIdentityClient) GetProfile(_ context.Context, req *identityv1.GetProfileRequest, _ ...grpc.CallOption) (*identityv1.GetProfileResponse, error) {
	return &identityv1.GetProfileResponse{User: &identityv1.User{Id: req.GetUserId(), Name: "Me"}}, nil
}

func (f *fakeIdentityClient) UpdateProfile(_ context.Context, req *identityv1.UpdateProfileRequest, _ ...grpc.CallOption) (*identityv1.UpdateProfileResponse, error) {
	if f.updateProfileFn != nil {
		return f.updateProfileFn(req)
	}
	return &identityv1.UpdateProfileResponse{User: &identityv1.User{Id: req.GetUserId(), Name: "User"}}, nil
}

func (f *fakeIdentityClient) Refresh(_ context.Context, _ *identityv1.RefreshRequest, _ ...grpc.CallOption) (*identityv1.RefreshResponse, error) {
	return nil, f.refreshErr
}

func (f *fakeIdentityClient) AdminSetUserBlock(_ context.Context, _ *identityv1.AdminSetUserBlockRequest, _ ...grpc.CallOption) (*identityv1.AdminSetUserBlockResponse, error) {
	if f.blockResp != nil {
		return f.blockResp, nil
	}
	return &identityv1.AdminSetUserBlockResponse{User: &identityv1.User{Id: uuid.NewString(), Name: "Target"}}, nil
}

func (f *fakeIdentityClient) EnableTwoFactor(_ context.Context, req *identityv1.EnableTwoFactorRequest, _ ...grpc.CallOption) (*identityv1.EnableTwoFactorResponse, error) {
	if f.enable2FAFn != nil {
		if err := f.enable2FAFn(req); err != nil {
			return nil, err
		}
	}
	return &identityv1.EnableTwoFactorResponse{}, nil
}

func (f *fakeIdentityClient) DisableTwoFactor(_ context.Context, req *identityv1.DisableTwoFactorRequest, _ ...grpc.CallOption) (*identityv1.DisableTwoFactorResponse, error) {
	if f.disable2FAFn != nil {
		return f.disable2FAFn(req)
	}
	return &identityv1.DisableTwoFactorResponse{}, nil
}

func (f *fakeIdentityClient) GetUserByID(_ context.Context, req *identityv1.GetUserByIDRequest, _ ...grpc.CallOption) (*identityv1.GetUserByIDResponse, error) {
	return &identityv1.GetUserByIDResponse{
		User: &identityv1.User{
			Id:   req.GetUserId(),
			Name: "Author Zero",
			Role: identityv1.UserRole_USER_ROLE_USER,
		},
	}, nil
}

func (f *fakeIdentityClient) ListUsers(_ context.Context, _ *identityv1.ListUsersRequest, _ ...grpc.CallOption) (*identityv1.ListUsersResponse, error) {
	return &identityv1.ListUsersResponse{
		Users: []*identityv1.User{
			{
				Id:              uuid.NewString(),
				Name:            "Public Author",
				Email:           "secret@example.com",
				Role:            identityv1.UserRole_USER_ROLE_USER,
				TwoFactorMethod: identityv1.TwoFactorMethod_TWO_FACTOR_METHOD_TOTP,
			},
		},
	}, nil
}

func TestRefreshCookieHandlingOnErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// при 503 Unavailable cookie refresh_token не должна очищаться
	client503 := &fakeIdentityClient{refreshErr: status.Error(codes.Unavailable, "identity down")}
	h503 := NewAuthHandler(client503, time.Second, "development")
	r503 := gin.New()
	r503.Use(middleware.RequestID())
	r503.POST("/refresh", h503.Refresh)

	req := httptest.NewRequest(http.MethodPost, "/refresh", nil)
	req.AddCookie(&http.Cookie{Name: refreshCookieName, Value: "valid-looking-token"})
	rec := httptest.NewRecorder()
	r503.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("503 status = %d, want 503", rec.Code)
	}
	if setCookie := rec.Header().Get("Set-Cookie"); setCookie != "" {
		t.Fatalf("expected refresh cookie NOT to be cleared on 503, got Set-Cookie: %q", setCookie)
	}

	// при 401 Unauthenticated cookie должна очищаться (Max-Age=0)
	client401 := &fakeIdentityClient{refreshErr: status.Error(codes.Unauthenticated, "expired")}
	h401 := NewAuthHandler(client401, time.Second, "development")
	r401 := gin.New()
	r401.Use(middleware.RequestID())
	r401.POST("/refresh", h401.Refresh)

	req = httptest.NewRequest(http.MethodPost, "/refresh", nil)
	req.AddCookie(&http.Cookie{Name: refreshCookieName, Value: "expired-token"})
	rec = httptest.NewRecorder()
	r401.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("401 status = %d, want 401", rec.Code)
	}
	if setCookie := rec.Header().Get("Set-Cookie"); !strings.Contains(setCookie, "Max-Age=0") {
		t.Fatalf("expected refresh cookie to be cleared on 401, got Set-Cookie: %q", setCookie)
	}
}

func TestAdminSelfProtectionAndBlockValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	adminID := uuid.NewString()
	otherID := uuid.NewString()

	h := NewUsersHandler(&fakeIdentityClient{}, &fakeSubClient{}, time.Second, nil)
	r := gin.New()
	r.Use(middleware.RequestID(), func(c *gin.Context) {
		c.Set(middleware.CtxUserID, adminID)
		c.Next()
	})
	r.GET("/authors", h.ListAuthors)
	r.GET("/authors/:id", h.GetAuthorByID)
	r.PATCH("/admin/users/:id/block", h.AdminSetUserBlock)
	r.PUT("/admin/users/:id", h.AdminUpdateUser)
	r.DELETE("/admin/users/:id", h.AdminDeleteUser)

	// 1. Пустой JSON {} на /block -> 400 (а не случайная разблокировка)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/admin/users/"+otherID+"/block", bytes.NewBufferString(`{}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty body on /block = %d, want 400", rec.Code)
	}

	// 2. Самоблокировка (включая UUID в верхнем регистре) -> 403
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/admin/users/"+strings.ToUpper(adminID)+"/block", bytes.NewBufferString(`{"is_block":true}`)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("self-block = %d, want 403", rec.Code)
	}

	// 3. Самоудаление -> 403
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/admin/users/"+adminID, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("self-delete = %d, want 403", rec.Code)
	}

	// 4. Смена собственной роли (PUT) -> 403
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/admin/users/"+adminID, bytes.NewBufferString(`{"role":"user"}`)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("self-role-change = %d, want 403", rec.Code)
	}

	// 5. Явная разблокировка другого пользователя {"is_block": false} -> 200
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/admin/users/"+otherID+"/block", bytes.NewBufferString(`{"is_block":false}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("unblock other user = %d, want 200", rec.Code)
	}

	// 6. Публичный /authors скрывает email и two_factor_method даже если клиент вернул их в gRPC
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/authors", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list authors = %d, want 200", rec.Code)
	}
	raw := rec.Body.String()
	if strings.Contains(raw, "secret@example.com") || strings.Contains(raw, "two_factor_method") {
		t.Fatalf("private fields leaked in public /authors: %s", raw)
	}

	// 7. Детальный профиль /authors/:id всегда возвращает нулевые followers_count и following_count
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/authors/"+otherID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("get author by id = %d, want 200", rec.Code)
	}
	var authorResp map[string]map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &authorResp); err != nil {
		t.Fatal(err)
	}
	if _, ok := authorResp["author"]["followers_count"]; !ok {
		t.Fatalf("expected followers_count in JSON even when 0: %s", rec.Body.String())
	}
	if _, ok := authorResp["author"]["following_count"]; !ok {
		t.Fatalf("expected following_count in JSON even when 0: %s", rec.Body.String())
	}
}

func TestSettingsUUIDAndTwoFactorHandlers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var gotMethod identityv1.TwoFactorMethod
	var gotCode string

	client := &fakeIdentityClient{
		enable2FAFn: func(req *identityv1.EnableTwoFactorRequest) error {
			gotMethod = req.GetMethod()
			gotCode = req.GetCode()
			return nil
		},
		disable2FAFn: func(req *identityv1.DisableTwoFactorRequest) (*identityv1.DisableTwoFactorResponse, error) {
			if req.GetCode() == "" {
				return &identityv1.DisableTwoFactorResponse{CodeSent: true}, nil
			}
			return &identityv1.DisableTwoFactorResponse{CodeSent: false}, nil
		},
	}
	h := NewSettingsHandler(client, nil, nil, time.Second, "development", nil)
	r := gin.New()
	r.Use(middleware.RequestID(), func(c *gin.Context) {
		c.Set(middleware.CtxUserID, uuid.NewString())
		c.Next()
	})
	r.DELETE("/settings/sessions/:id", h.RevokeSession)
	r.POST("/settings/2fa/enable", h.EnableTwoFactor)
	r.POST("/settings/2fa/disable", h.DisableTwoFactor)

	// 1. Невалидный UUID сессии -> 400
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/settings/sessions/not-a-uuid", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid session UUID = %d, want 400", rec.Code)
	}

	// 2. Регистр и пробелы в method/code для Email 2FA -> сообщение об отправке кода
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/settings/2fa/enable", bytes.NewBufferString(`{"method":" EMAIL ","code":"   "}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("EnableTwoFactor status = %d, want 200", rec.Code)
	}
	if gotMethod != identityv1.TwoFactorMethod_TWO_FACTOR_METHOD_EMAIL || gotCode != "" {
		t.Fatalf("unexpected gRPC args: method=%v code=%q", gotMethod, gotCode)
	}
	var resp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["message"] != "Код подтверждения отправлен на почту" {
		t.Fatalf("unexpected message: %q", resp["message"])
	}

	// 3. DisableTwoFactor при code_sent=true возвращает сообщение об отправке кода, при code_sent=false - об отключении
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/settings/2fa/disable", bytes.NewBufferString(`{"password":"Password#1"}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Код подтверждения отправлен на почту") {
		t.Fatalf("DisableTwoFactor step 1 unexpected: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/settings/2fa/disable", bytes.NewBufferString(`{"password":"Password#1","code":"123456"}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Двухфакторная аутентификация отключена") {
		t.Fatalf("DisableTwoFactor step 2 unexpected: %d %s", rec.Code, rec.Body.String())
	}
}

type fakePubClient struct {
	publicationv1.PublicationServiceClient
	lastCreate    *publicationv1.CreatePublicationRequest
	lastAuthorIDs []string
	deletedIDs    []string
	updateResp    *publicationv1.UpdatePublicationResponse
}

func (f *fakePubClient) CreatePublication(_ context.Context, req *publicationv1.CreatePublicationRequest, _ ...grpc.CallOption) (*publicationv1.CreatePublicationResponse, error) {
	f.lastCreate = req
	return &publicationv1.CreatePublicationResponse{
		Publication: &publicationv1.Publication{
			Id:          uuid.NewString(),
			UserId:      req.GetUserId(),
			Title:       req.GetTitle(),
			ContentJson: req.GetContentJson(),
			MediaIds:    req.GetMediaIds(),
		},
	}, nil
}

func (f *fakePubClient) UpdatePublication(_ context.Context, _ *publicationv1.UpdatePublicationRequest, _ ...grpc.CallOption) (*publicationv1.UpdatePublicationResponse, error) {
	return f.updateResp, nil
}

func (f *fakePubClient) DeletePublication(_ context.Context, req *publicationv1.DeletePublicationRequest, _ ...grpc.CallOption) (*publicationv1.DeletePublicationResponse, error) {
	f.deletedIDs = append(f.deletedIDs, req.GetId())
	return &publicationv1.DeletePublicationResponse{}, nil
}

func (f *fakePubClient) ListPublicationsByAuthors(_ context.Context, req *publicationv1.ListPublicationsByAuthorsRequest, _ ...grpc.CallOption) (*publicationv1.ListPublicationsByAuthorsResponse, error) {
	f.lastAuthorIDs = req.GetAuthorIds()
	return &publicationv1.ListPublicationsByAuthorsResponse{}, nil
}

func (f *fakePubClient) CheckFavoritesBatch(_ context.Context, _ *publicationv1.CheckFavoritesBatchRequest, _ ...grpc.CallOption) (*publicationv1.CheckFavoritesBatchResponse, error) {
	return &publicationv1.CheckFavoritesBatchResponse{Favorites: map[string]bool{}}, nil
}

type fakeSubClient struct {
	subscriptionv1.SubscriptionServiceClient
	subscribed bool
}

func (f *fakeSubClient) Subscribe(_ context.Context, _ *subscriptionv1.SubscribeRequest, _ ...grpc.CallOption) (*subscriptionv1.SubscribeResponse, error) {
	f.subscribed = true
	return &subscriptionv1.SubscribeResponse{}, nil
}

func (f *fakeSubClient) GetStats(_ context.Context, _ *subscriptionv1.GetStatsRequest, _ ...grpc.CallOption) (*subscriptionv1.GetStatsResponse, error) {
	return &subscriptionv1.GetStatsResponse{FollowersCount: 0, FollowingCount: 0}, nil
}

func (f *fakeSubClient) CheckBatchSubscribed(_ context.Context, _ *subscriptionv1.CheckBatchSubscribedRequest, _ ...grpc.CallOption) (*subscriptionv1.CheckBatchSubscribedResponse, error) {
	return &subscriptionv1.CheckBatchSubscribedResponse{Subscribed: map[string]bool{}}, nil
}

type fakeSubInternalClient struct {
	subscriptionv1.SubscriptionInternalServiceClient
	pages map[string]*subscriptionv1.GetFollowingIDsResponse
}

func (f *fakeSubInternalClient) GetFollowingIDs(_ context.Context, req *subscriptionv1.GetFollowingIDsRequest, _ ...grpc.CallOption) (*subscriptionv1.GetFollowingIDsResponse, error) {
	if resp, ok := f.pages[req.GetCursor()]; ok {
		return resp, nil
	}
	return &subscriptionv1.GetFollowingIDsResponse{}, nil
}

type fakeIDInternal struct {
	identityv1.IdentityInternalServiceClient
	access *identityv1.CheckUserAccessResponse
}

func (f *fakeIDInternal) CheckUserAccess(_ context.Context, _ *identityv1.CheckUserAccessRequest, _ ...grpc.CallOption) (*identityv1.CheckUserAccessResponse, error) {
	return f.access, nil
}

func TestPublicationsAndSubscriptionsGatewayHandlers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	userID := uuid.NewString()
	targetID := uuid.NewString()
	a1 := uuid.NewString()
	a2 := uuid.NewString()

	pubCli := &fakePubClient{}
	subInternal := &fakeSubInternalClient{
		pages: map[string]*subscriptionv1.GetFollowingIDsResponse{
			"": {TargetIds: []string{a1}, NextCursor: a1, HasMore: true},
			a1: {TargetIds: []string{a2}, NextCursor: "", HasMore: false},
		},
	}
	pubH := NewPublicationsHandler(pubCli, subInternal, nil, nil, time.Second, nil)

	subCli := &fakeSubClient{}
	subHMissing := NewSubscriptionsHandler(subCli, &fakeIDInternal{access: &identityv1.CheckUserAccessResponse{Exists: false}}, time.Second, nil)
	subHBlocked := NewSubscriptionsHandler(subCli, &fakeIDInternal{access: &identityv1.CheckUserAccessResponse{Exists: true, IsBlock: true}}, time.Second, nil)
	subHValid := NewSubscriptionsHandler(subCli, &fakeIDInternal{access: &identityv1.CheckUserAccessResponse{Exists: true}}, time.Second, nil)

	r := gin.New()
	r.Use(middleware.RequestID(), func(c *gin.Context) {
		c.Set(middleware.CtxUserID, userID)
		c.Next()
	})
	r.POST("/publications", pubH.CreatePublication)
	r.GET("/publications/following", pubH.GetFollowingFeed)
	r.POST("/subscriptions/missing/:target_id", subHMissing.Subscribe)
	r.POST("/subscriptions/blocked/:target_id", subHBlocked.Subscribe)
	r.POST("/subscriptions/:target_id", subHValid.Subscribe)

	// 1. CreatePublication всегда берёт user_id из JWT-контекста
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/publications", bytes.NewBufferString(`{"title":"Привет","content":{"type":"doc","content":[]},"categories":["Go"]}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("CreatePublication = %d, want 201 (%s)", rec.Code, rec.Body.String())
	}
	if pubCli.lastCreate.GetUserId() != userID {
		t.Fatalf("CreatePublication user_id = %q, want %q", pubCli.lastCreate.GetUserId(), userID)
	}

	// 2. GetFollowingFeed собирает все страницы cursor-пагинации GetFollowingIDs
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/publications/following", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GetFollowingFeed = %d, want 200", rec.Code)
	}
	if len(pubCli.lastAuthorIDs) != 2 || pubCli.lastAuthorIDs[0] != a1 || pubCli.lastAuthorIDs[1] != a2 {
		t.Fatalf("expected 2 paginated author IDs, got %v", pubCli.lastAuthorIDs)
	}

	// 3. Самоподписка (в том числе в верхнем регистре) -> 400 SELF_SUBSCRIBE
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/subscriptions/"+strings.ToUpper(userID), nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("self-subscribe = %d, want 400", rec.Code)
	}
	var errResp apperr.HTTPResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil || errResp.Reason != apperr.ReasonSelfSubscribe {
		t.Fatalf("expected SELF_SUBSCRIBE reason, got %+v err=%v", errResp, err)
	}

	// 4. Подписка на несуществующего пользователя -> 404
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/subscriptions/missing/"+targetID, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("subscribe missing target = %d, want 404", rec.Code)
	}

	// 5. Подписка на заблокированного пользователя -> 403 USER_BLOCKED
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/subscriptions/blocked/"+targetID, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("subscribe blocked target = %d, want 403", rec.Code)
	}

	// 6. Подписка на существующего пользователя -> 200
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/subscriptions/"+targetID, nil))
	if rec.Code != http.StatusOK || !subCli.subscribed {
		t.Fatalf("valid subscribe = %d subscribed=%v", rec.Code, subCli.subscribed)
	}
}

type fakeMediaClient struct {
	mediav1.MediaServiceClient
	lastUpload *mediav1.UploadMediaRequest
}

func (f *fakeMediaClient) UploadMedia(_ context.Context, req *mediav1.UploadMediaRequest, _ ...grpc.CallOption) (*mediav1.UploadMediaResponse, error) {
	f.lastUpload = req
	return &mediav1.UploadMediaResponse{
		File: &mediav1.MediaFile{
			Id:        uuid.NewString(),
			Url:       "/media/avatars/" + req.GetOwnerId() + "/test.webp",
			MimeType:  "image/webp",
			SizeBytes: int64(len(req.GetContent())),
			Purpose:   req.GetPurpose(),
		},
	}, nil
}

type fakeMediaInternalClient struct {
	mediav1.MediaInternalServiceClient
	attached  []*mediav1.AttachMediaRequest
	detached  []*mediav1.DetachMediaRequest
	attachErr error
}

func (f *fakeMediaInternalClient) AttachMedia(_ context.Context, req *mediav1.AttachMediaRequest, _ ...grpc.CallOption) (*mediav1.AttachMediaResponse, error) {
	f.attached = append(f.attached, req)
	if f.attachErr != nil {
		return nil, f.attachErr
	}
	urls := make(map[string]string, len(req.GetMediaIds()))
	bucket := "publications"
	if req.GetPurpose() == mediav1.MediaPurpose_MEDIA_PURPOSE_AVATAR {
		bucket = "avatars"
	}
	for _, mid := range req.GetMediaIds() {
		urls[mid] = "/media/" + bucket + "/" + req.GetOwnerId() + "/" + mid + ".webp"
	}
	return &mediav1.AttachMediaResponse{Urls: urls}, nil
}

func (f *fakeMediaInternalClient) DetachMedia(_ context.Context, req *mediav1.DetachMediaRequest, _ ...grpc.CallOption) (*mediav1.DetachMediaResponse, error) {
	f.detached = append(f.detached, req)
	return &mediav1.DetachMediaResponse{}, nil
}

func TestMediaUploadAndProfileAndPublicationAttachDetach(t *testing.T) {
	gin.SetMode(gin.TestMode)
	userID := uuid.NewString()
	authorID := uuid.NewString()
	pubID := uuid.NewString()
	oldAvatarID := uuid.NewString()
	newAvatarID := uuid.NewString()
	keepPicID := uuid.NewString()
	removedPicID := uuid.NewString()

	mediaCli := &fakeMediaClient{}
	mediaInt := &fakeMediaInternalClient{}
	mediaH := NewMediaHandler(mediaCli, time.Second)

	var gotProfileAvatarURL string
	idCli := &fakeIdentityClient{
		updateProfileFn: func(req *identityv1.UpdateProfileRequest) (*identityv1.UpdateProfileResponse, error) {
			gotProfileAvatarURL = req.GetAvatarUrl()
			return &identityv1.UpdateProfileResponse{
				User:                  &identityv1.User{Id: req.GetUserId(), Name: "Updated"},
				PreviousAvatarMediaId: &oldAvatarID,
			}, nil
		},
	}
	settingsH := NewSettingsHandler(idCli, mediaInt, nil, time.Second, "development", nil)

	pubCli := &fakePubClient{
		updateResp: &publicationv1.UpdatePublicationResponse{
			Publication: &publicationv1.Publication{
				Id:       pubID,
				UserId:   authorID,
				Title:    "Edited",
				MediaIds: []string{keepPicID},
			},
			DetachedMediaIds: []string{removedPicID},
		},
	}
	pubsH := NewPublicationsHandler(pubCli, nil, nil, mediaInt, time.Second, nil)

	r := gin.New()
	r.Use(middleware.RequestID(), func(c *gin.Context) {
		c.Set(middleware.CtxUserID, userID)
		c.Set(middleware.CtxRole, "admin")
		c.Next()
	})
	r.POST("/media/upload", mediaH.Upload)
	r.PATCH("/settings/profile", settingsH.UpdateProfile)
	r.POST("/publications", pubsH.CreatePublication)
	r.PATCH("/publications/:id", pubsH.UpdatePublication)

	// 1. Загрузка валидного multipart с purpose=avatar -> 201
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("purpose", "avatar")
	part, err := mw.CreateFormFile("file", "pic.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("fake-image-bytes"))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/media/upload", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload status = %d, want 201 (%s)", rec.Code, rec.Body.String())
	}
	if mediaCli.lastUpload == nil || mediaCli.lastUpload.GetOwnerId() != userID || mediaCli.lastUpload.GetPurpose() != mediav1.MediaPurpose_MEDIA_PURPOSE_AVATAR {
		t.Fatalf("unexpected upload gRPC req: %+v", mediaCli.lastUpload)
	}

	// 2. Превышение лимита аватара (>5 МБ) -> 413 MEDIA_TOO_LARGE
	var bigBody bytes.Buffer
	mwBig := multipart.NewWriter(&bigBody)
	_ = mwBig.WriteField("purpose", "avatar")
	bigPart, _ := mwBig.CreateFormFile("file", "big.png")
	_, _ = bigPart.Write(make([]byte, maxAvatarUploadBytes+10))
	_ = mwBig.Close()
	reqBig := httptest.NewRequest(http.MethodPost, "/media/upload", &bigBody)
	reqBig.Header.Set("Content-Type", mwBig.FormDataContentType())
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, reqBig)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized avatar upload = %d, want 413 (%s)", rec.Code, rec.Body.String())
	}

	// 3. Некорректный purpose -> 400
	var badBody bytes.Buffer
	mw2 := multipart.NewWriter(&badBody)
	_ = mw2.WriteField("purpose", "unknown")
	_ = mw2.Close()
	req2 := httptest.NewRequest(http.MethodPost, "/media/upload", &badBody)
	req2.Header.Set("Content-Type", mw2.FormDataContentType())
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req2)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid purpose status = %d, want 400", rec.Code)
	}

	// 4. Подмена /media/... avatar_url без avatar_media_id -> 400
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/settings/profile", bytes.NewBufferString(`{"avatar_url":"/media/avatars/victim/x.webp"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("spoofed /media avatar_url without id = %d, want 400", rec.Code)
	}

	// 5. Несовпадающий avatar_url при переданном avatar_media_id -> 400
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/settings/profile", bytes.NewBufferString(`{"avatar_url":"/media/avatars/victim/x.webp","avatar_media_id":"`+newAvatarID+`"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("mismatched avatar_url = %d, want 400", rec.Code)
	}

	// 6. Валидное обновление профиля автоподставляет каноничный avatar_url и отвязывает старый аватар по entity_id + purpose
	mediaInt.attached = nil
	mediaInt.detached = nil
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/settings/profile", bytes.NewBufferString(`{"avatar_media_id":"`+strings.ToUpper(newAvatarID)+`"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("update profile status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	wantURL := "/media/avatars/" + userID + "/" + newAvatarID + ".webp"
	if gotProfileAvatarURL != wantURL {
		t.Fatalf("canonical avatar_url = %q, want %q", gotProfileAvatarURL, wantURL)
	}
	if len(mediaInt.attached) != 1 || mediaInt.attached[0].GetPurpose() != mediav1.MediaPurpose_MEDIA_PURPOSE_AVATAR {
		t.Fatalf("expected AttachMedia(AVATAR), got %+v", mediaInt.attached)
	}
	if len(mediaInt.detached) != 1 || mediaInt.detached[0].GetEntityId() != userID || mediaInt.detached[0].GetPurpose() != mediav1.MediaPurpose_MEDIA_PURPOSE_AVATAR || mediaInt.detached[0].GetMediaIds()[0] != oldAvatarID {
		t.Fatalf("expected DetachMedia(AVATAR, entity=%s, id=%s), got %+v", userID, oldAvatarID, mediaInt.detached)
	}

	// 7. UpdatePublication админом передаёт EntityOwnerId=authorID в AttachMedia и EntityId=pubID + Purpose=PUBLICATION в DetachMedia
	mediaInt.attached = nil
	mediaInt.detached = nil
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/publications/"+pubID, bytes.NewBufferString(`{"media_ids":["`+keepPicID+`"]}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("update publication = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if len(mediaInt.attached) != 1 || mediaInt.attached[0].GetOwnerId() != userID || mediaInt.attached[0].GetEntityOwnerId() != authorID || mediaInt.attached[0].GetPurpose() != mediav1.MediaPurpose_MEDIA_PURPOSE_PUBLICATION {
		t.Fatalf("unexpected admin AttachMedia: %+v", mediaInt.attached)
	}
	if len(mediaInt.detached) != 1 || mediaInt.detached[0].GetOwnerId() != authorID || mediaInt.detached[0].GetEntityId() != pubID || mediaInt.detached[0].GetPurpose() != mediav1.MediaPurpose_MEDIA_PURPOSE_PUBLICATION {
		t.Fatalf("unexpected admin DetachMedia: %+v", mediaInt.detached)
	}

	// 8. CreatePublication компенсирует (удаляет) пост при ошибке AttachMedia
	mediaInt.attachErr = status.Error(codes.InvalidArgument, "foreign media")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/publications", bytes.NewBufferString(`{"title":"Пост","content":{"type":"doc","content":[]},"media_ids":["`+keepPicID+`"]}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("create pub with rejected media = %d, want 400", rec.Code)
	}
	if len(pubCli.deletedIDs) != 1 {
		t.Fatalf("expected compensation DeletePublication, deletedIDs=%v", pubCli.deletedIDs)
	}
}

type fakeNotifClient struct {
	notificationv1.NotificationServiceClient
	prefs    *notificationv1.NotificationPreferences
	prefsErr error
	items    []*notificationv1.Notification
}

func (f *fakeNotifClient) GetPreferences(_ context.Context, _ *notificationv1.GetPreferencesRequest, _ ...grpc.CallOption) (*notificationv1.GetPreferencesResponse, error) {
	if f.prefsErr != nil {
		return nil, f.prefsErr
	}
	return &notificationv1.GetPreferencesResponse{Preferences: f.prefs}, nil
}

func (f *fakeNotifClient) ListNotifications(_ context.Context, _ *notificationv1.ListNotificationsRequest, _ ...grpc.CallOption) (*notificationv1.ListNotificationsResponse, error) {
	return &notificationv1.ListNotificationsResponse{
		Notifications: f.items,
		UnreadCount:   int64(len(f.items)),
	}, nil
}

type fakeTicketStore struct {
	tickets map[string]cache.WSTicketData
	seq     int
}

func (f *fakeTicketStore) IssueWSTicket(_ context.Context, data cache.WSTicketData, _ time.Duration) (string, error) {
	f.seq++
	tok := "ticket-" + data.UserID + "-" + uuid.NewString()
	f.tickets[tok] = data
	return tok, nil
}

func (f *fakeTicketStore) ConsumeWSTicket(_ context.Context, ticket string) (cache.WSTicketData, error) {
	td, ok := f.tickets[ticket]
	if !ok {
		return cache.WSTicketData{}, cache.ErrInvalidWSTicket
	}
	delete(f.tickets, ticket)
	return td, nil
}

type fakeAccessCache struct {
	revoked bool
	cached  *cache.AccessState
	err     error
}

func (f *fakeAccessCache) CheckAccessAndRevocation(_ context.Context, _, _ string, _ int64) (bool, *cache.AccessState, error) {
	return f.revoked, f.cached, f.err
}

func (f *fakeAccessCache) SetAccess(_ context.Context, _ string, _ cache.AccessState, _ time.Duration) {
}

func (f *fakeIDInternal) GetUsersByIDs(_ context.Context, req *identityv1.GetUsersByIDsRequest, _ ...grpc.CallOption) (*identityv1.GetUsersByIDsResponse, error) {
	out := make(map[string]*identityv1.UserSummary, len(req.GetUserIds()))
	for _, id := range req.GetUserIds() {
		out[id] = &identityv1.UserSummary{Id: id, Name: "Actor Name"}
	}
	return &identityv1.GetUsersByIDsResponse{Users: out}, nil
}

func TestNotificationsSettingsAggregationAndWSTicketProxy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	userID := uuid.NewString()
	sessionID := uuid.NewString()
	actorID := uuid.NewString()
	entityID := uuid.NewString()

	notifCli := &fakeNotifClient{
		prefs: &notificationv1.NotificationPreferences{
			OnNewSubscriber:        true,
			OnNewPublication:       false,
			OnPublicationFavorited: true,
			SoundEnabled:           false,
		},
		items: []*notificationv1.Notification{
			{
				Id:          uuid.NewString(),
				RecipientId: userID,
				ActorId:     actorID,
				Type:        notificationv1.NotificationType_NOTIFICATION_TYPE_NEW_SUBSCRIBER,
				EntityId:    entityID,
				PayloadJson: []byte(`{}`),
			},
		},
	}

	var gotInternalUID, gotInternalSecret, gotAuth, gotCookie string
	wsBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotInternalUID = r.Header.Get(headerInternalUserID)
		gotInternalSecret = r.Header.Get(headerInternalSecret)
		gotAuth = r.Header.Get("Authorization")
		gotCookie = r.Header.Get("Cookie")
		w.WriteHeader(http.StatusOK)
	}))
	defer wsBackend.Close()

	tickets := &fakeTicketStore{tickets: make(map[string]cache.WSTicketData)}
	accessCache := &fakeAccessCache{}
	idInternal := &fakeIDInternal{access: &identityv1.CheckUserAccessResponse{Exists: true, IsBlock: false, SessionActive: true}}

	settingsH := NewSettingsHandler(&fakeIdentityClient{}, nil, notifCli, time.Second, "development", nil)
	notifH, err := NewNotificationsHandler(notifCli, idInternal, tickets, accessCache, wsBackend.URL, "secret-123", time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	r.Use(middleware.RequestID(), func(c *gin.Context) {
		c.Set(middleware.CtxUserID, userID)
		c.Set(middleware.CtxSessionID, sessionID)
		c.Set(middleware.CtxTokenIAT, time.Now().UnixMilli())
		c.Next()
	})
	r.GET("/settings", settingsH.GetAll)
	r.GET("/notifications", notifH.ListNotifications)
	r.POST("/ws/ticket", notifH.IssueWSTicket)
	r.GET("/ws", notifH.ProxyWS)

	// 1. GET /settings агрегирует профиль + notification_preferences
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"notification_preferences"`) || !strings.Contains(rec.Body.String(), `"sound_enabled":false`) {
		t.Fatalf("GET /settings unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// при сбое notification-service возвращается notification_preferences: null вместо true-дефолтов
	notifCli.prefsErr = errors.New("notification service down")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"notification_preferences":null`) {
		t.Fatalf("GET /settings degraded expected null prefs, got: %d %s", rec.Code, rec.Body.String())
	}
	notifCli.prefsErr = nil

	// 2. GET /notifications обогащает actor из identity-service
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/notifications", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"Actor Name"`) {
		t.Fatalf("GET /notifications unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// 3. одноразовый WS-тикет: обычный HTTP GET без Upgrade: websocket -> 400 и не сжигает тикет
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/ws/ticket", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /ws/ticket = %d, want 200", rec.Code)
	}
	var tResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &tResp); err != nil {
		t.Fatal(err)
	}
	tok := tResp["ticket"].(string)

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ws?ticket="+tok, nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("plain HTTP GET /ws = %d, want 400", rec.Code)
	}

	// запрос с Upgrade: websocket и попыткой подмены/вырезания X-Notely-User-ID через Connection проксируется корректно
	wsReq := httptest.NewRequest(http.MethodGet, "/ws?ticket="+tok, nil)
	wsReq.Header.Set("Upgrade", "websocket")
	wsReq.Header.Set("Connection", "Upgrade, "+headerInternalUserID)
	wsReq.Header.Set(headerInternalUserID, "spoofed-id")
	wsReq.Header.Set("Authorization", "Bearer leaked-token")
	wsReq.Header.Set("Cookie", "refresh_token=leaked")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, wsReq)
	if rec.Code != http.StatusOK || gotInternalUID != userID || gotInternalSecret != "secret-123" || gotAuth != "" || gotCookie != "" {
		t.Fatalf("WS proxy failed: code=%d uid=%q secret=%q auth=%q cookie=%q", rec.Code, gotInternalUID, gotInternalSecret, gotAuth, gotCookie)
	}

	// повторное использование того же тикета -> 401
	wsReuse := httptest.NewRequest(http.MethodGet, "/ws?ticket="+tok, nil)
	wsReuse.Header.Set("Upgrade", "websocket")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, wsReuse)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("reused WS ticket = %d, want 401", rec.Code)
	}

	// 4. отозванная сессия после выдачи тикета -> 401
	accessCache.revoked = true
	tokRevoked, _ := tickets.IssueWSTicket(context.Background(), cache.WSTicketData{UserID: userID, SessionID: sessionID, TokenIATMs: time.Now().UnixMilli()}, time.Minute)
	wsRevoked := httptest.NewRequest(http.MethodGet, "/ws?ticket="+tokRevoked, nil)
	wsRevoked.Header.Set("Upgrade", "websocket")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, wsRevoked)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked session WS = %d, want 401", rec.Code)
	}
	accessCache.revoked = false

	// 5. заблокированный пользователь получает 403 при попытке открыть /ws
	idInternal.access = &identityv1.CheckUserAccessResponse{Exists: true, IsBlock: true, SessionActive: true}
	tok2, _ := tickets.IssueWSTicket(context.Background(), cache.WSTicketData{UserID: userID, SessionID: sessionID, TokenIATMs: time.Now().UnixMilli()}, time.Minute)
	wsBlocked := httptest.NewRequest(http.MethodGet, "/ws?ticket="+tok2, nil)
	wsBlocked.Header.Set("Upgrade", "websocket")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, wsBlocked)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("blocked user WS = %d, want 403", rec.Code)
	}
}

func TestWSProxyRealUpgradeAndHijack(t *testing.T) {
	gin.SetMode(gin.TestMode)
	userID := uuid.NewString()
	sessionID := uuid.NewString()

	backendGotCh := make(chan string, 1)
	wsBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") ||
			r.Header.Get(headerInternalUserID) != userID ||
			r.Header.Get(headerInternalSecret) != "hijack-secret" {
			http.Error(w, "bad upstream headers", http.StatusBadRequest)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\nPING")
		_ = rw.Flush()

		buf := make([]byte, 4)
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := io.ReadFull(rw, buf); err == nil {
			backendGotCh <- string(buf)
		}
	}))
	defer wsBackend.Close()

	tickets := &fakeTicketStore{tickets: make(map[string]cache.WSTicketData)}
	accessCache := &fakeAccessCache{}
	idInternal := &fakeIDInternal{access: &identityv1.CheckUserAccessResponse{Exists: true, IsBlock: false, SessionActive: true}}
	notifH, err := NewNotificationsHandler(nil, idInternal, tickets, accessCache, wsBackend.URL, "hijack-secret", time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	r.Use(middleware.RequestID())
	r.GET("/ws", notifH.ProxyWS)

	gwSrv := httptest.NewServer(r)
	defer gwSrv.Close()

	tok, err := tickets.IssueWSTicket(context.Background(), cache.WSTicketData{
		UserID:     userID,
		SessionID:  sessionID,
		TokenIATMs: time.Now().UnixMilli(),
	}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	rawConn, err := net.DialTimeout("tcp", gwSrv.Listener.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial gateway failed: %v", err)
	}
	defer rawConn.Close()
	_ = rawConn.SetDeadline(time.Now().Add(3 * time.Second))

	reqText := "GET /ws?ticket=" + tok + " HTTP/1.1\r\n" +
		"Host: " + gwSrv.Listener.Addr().String() + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade, " + headerInternalUserID + "\r\n" +
		headerInternalUserID + ": spoofed\r\n" +
		"\r\n"
	if _, err := rawConn.Write([]byte(reqText)); err != nil {
		t.Fatalf("write upgrade req: %v", err)
	}

	br := bufio.NewReader(rawConn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101 Switching Protocols") {
		t.Fatalf("expected 101 Switching Protocols, got %q err=%v", statusLine, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read response headers: %v", err)
		}
		if line == "\r\n" {
			break
		}
	}

	pingBuf := make([]byte, 4)
	if _, err := io.ReadFull(br, pingBuf); err != nil || string(pingBuf) != "PING" {
		t.Fatalf("expected PING over hijacked tunnel, got %q err=%v", string(pingBuf), err)
	}
	if _, err := rawConn.Write([]byte("PONG")); err != nil {
		t.Fatalf("write PONG: %v", err)
	}

	select {
	case got := <-backendGotCh:
		if got != "PONG" {
			t.Fatalf("backend got %q, want PONG", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for PONG on upstream backend")
	}
}
