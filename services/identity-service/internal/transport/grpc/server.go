package grpc

import (
	"context"
	"math"

	"github.com/maltira/notely/pkg/apperr"
	commonv1 "github.com/maltira/notely/proto/gen/go/common/v1"
	identityv1 "github.com/maltira/notely/proto/gen/go/identity/v1"
	"github.com/maltira/notely/services/identity-service/internal/domain"
	"github.com/maltira/notely/services/identity-service/internal/service"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Server реализует публичный IdentityServiceServer.
type Server struct {
	identityv1.UnimplementedIdentityServiceServer
	svc *service.IdentityService
}

// InternalServer реализует внутренний IdentityInternalServiceServer.
type InternalServer struct {
	identityv1.UnimplementedIdentityInternalServiceServer
	svc *service.IdentityService
}

func NewServer(svc *service.IdentityService) *Server {
	return &Server{svc: svc}
}

func NewInternalServer(svc *service.IdentityService) *InternalServer {
	return &InternalServer{svc: svc}
}

func (s *Server) Register(ctx context.Context, req *identityv1.RegisterRequest) (*identityv1.RegisterResponse, error) {
	u, tokens, err := s.svc.Register(ctx, req.GetName(), req.GetEmail(), req.GetPassword(), toClientMeta(req.GetClient()))
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.RegisterResponse{
		User:   toProtoUser(u, true),
		Tokens: toProtoTokens(tokens),
	}, nil
}

func (s *Server) Login(ctx context.Context, req *identityv1.LoginRequest) (*identityv1.LoginResponse, error) {
	res, err := s.svc.Login(ctx, req.GetEmail(), req.GetPassword(), toClientMeta(req.GetClient()))
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	resp := &identityv1.LoginResponse{
		TwoFactorRequired: res.TwoFactorRequired,
		ChallengeId:       res.ChallengeID,
		TwoFactorMethod:   toProto2FA(res.TwoFactorMethod),
	}
	if res.User != nil {
		resp.User = toProtoUser(res.User, true)
	}
	if res.Tokens != nil {
		resp.Tokens = toProtoTokens(res.Tokens)
	}
	return resp, nil
}

func (s *Server) VerifyTwoFactor(ctx context.Context, req *identityv1.VerifyTwoFactorRequest) (*identityv1.VerifyTwoFactorResponse, error) {
	u, tokens, err := s.svc.VerifyTwoFactor(ctx, req.GetChallengeId(), req.GetCode(), toClientMeta(req.GetClient()))
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.VerifyTwoFactorResponse{
		User:   toProtoUser(u, true),
		Tokens: toProtoTokens(tokens),
	}, nil
}

func (s *Server) Refresh(ctx context.Context, req *identityv1.RefreshRequest) (*identityv1.RefreshResponse, error) {
	u, tokens, err := s.svc.Refresh(ctx, req.GetRefreshToken(), toClientMeta(req.GetClient()))
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.RefreshResponse{
		User:   toProtoUser(u, true),
		Tokens: toProtoTokens(tokens),
	}, nil
}

func (s *Server) Logout(ctx context.Context, req *identityv1.LogoutRequest) (*identityv1.LogoutResponse, error) {
	if err := s.svc.Logout(ctx, req.GetUserId(), req.GetSessionId()); err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.LogoutResponse{}, nil
}

func (s *Server) RequestPasswordReset(ctx context.Context, req *identityv1.RequestPasswordResetRequest) (*identityv1.RequestPasswordResetResponse, error) {
	if err := s.svc.RequestPasswordReset(ctx, req.GetEmail()); err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.RequestPasswordResetResponse{}, nil
}

func (s *Server) ConfirmPasswordReset(ctx context.Context, req *identityv1.ConfirmPasswordResetRequest) (*identityv1.ConfirmPasswordResetResponse, error) {
	if err := s.svc.ConfirmPasswordReset(ctx, req.GetToken(), req.GetNewPassword()); err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.ConfirmPasswordResetResponse{}, nil
}

func (s *Server) SetupTOTP(ctx context.Context, req *identityv1.SetupTOTPRequest) (*identityv1.SetupTOTPResponse, error) {
	secret, otpURL, err := s.svc.SetupTOTP(ctx, req.GetUserId())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.SetupTOTPResponse{Secret: secret, OtpauthUrl: otpURL}, nil
}

func (s *Server) EnableTwoFactor(ctx context.Context, req *identityv1.EnableTwoFactorRequest) (*identityv1.EnableTwoFactorResponse, error) {
	if err := s.svc.EnableTwoFactor(ctx, req.GetUserId(), fromProto2FA(req.GetMethod()), req.GetCode()); err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.EnableTwoFactorResponse{}, nil
}

func (s *Server) DisableTwoFactor(ctx context.Context, req *identityv1.DisableTwoFactorRequest) (*identityv1.DisableTwoFactorResponse, error) {
	codeSent, err := s.svc.DisableTwoFactor(ctx, req.GetUserId(), req.GetPassword(), req.GetCode())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.DisableTwoFactorResponse{CodeSent: codeSent}, nil
}

func (s *Server) ListSessions(ctx context.Context, req *identityv1.ListSessionsRequest) (*identityv1.ListSessionsResponse, error) {
	sessions, err := s.svc.ListSessions(ctx, req.GetUserId())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	items := make([]*identityv1.Session, 0, len(sessions))
	for _, sess := range sessions {
		items = append(items, &identityv1.Session{
			Id:         sess.ID,
			Ip:         sess.IP,
			UserAgent:  sess.UserAgent,
			DeviceName: sess.DeviceName,
			IsCurrent:  sess.ID == req.GetCurrentSessionId(),
			LastUsedAt: timestamppb.New(sess.LastUsedAt),
			CreatedAt:  timestamppb.New(sess.CreatedAt),
		})
	}
	return &identityv1.ListSessionsResponse{Sessions: items}, nil
}

func (s *Server) RevokeSession(ctx context.Context, req *identityv1.RevokeSessionRequest) (*identityv1.RevokeSessionResponse, error) {
	if err := s.svc.RevokeSession(ctx, req.GetUserId(), req.GetSessionId()); err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.RevokeSessionResponse{}, nil
}

func (s *Server) RevokeOtherSessions(ctx context.Context, req *identityv1.RevokeOtherSessionsRequest) (*identityv1.RevokeOtherSessionsResponse, error) {
	if err := s.svc.RevokeOtherSessions(ctx, req.GetUserId(), req.GetCurrentSessionId()); err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.RevokeOtherSessionsResponse{}, nil
}

func (s *Server) RevokeAllSessions(ctx context.Context, req *identityv1.RevokeAllSessionsRequest) (*identityv1.RevokeAllSessionsResponse, error) {
	if err := s.svc.RevokeAllSessions(ctx, req.GetUserId()); err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.RevokeAllSessionsResponse{}, nil
}

func (s *Server) GetProfile(ctx context.Context, req *identityv1.GetProfileRequest) (*identityv1.GetProfileResponse, error) {
	u, err := s.svc.GetProfile(ctx, req.GetUserId())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.GetProfileResponse{
		User: toProtoUser(u, true),
	}, nil
}

func (s *Server) UpdateProfile(ctx context.Context, req *identityv1.UpdateProfileRequest) (*identityv1.UpdateProfileResponse, error) {
	u, prevMediaID, err := s.svc.UpdateProfile(ctx, service.UpdateProfileInput{
		UserID:        req.GetUserId(),
		Name:          req.Name,
		Description:   req.Description,
		AvatarURL:     req.AvatarUrl,
		AvatarMediaID: req.AvatarMediaId,
	})
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.UpdateProfileResponse{
		User:                  toProtoUser(u, true),
		PreviousAvatarMediaId: prevMediaID,
	}, nil
}

func (s *Server) ChangeEmail(ctx context.Context, req *identityv1.ChangeEmailRequest) (*identityv1.ChangeEmailResponse, error) {
	u, err := s.svc.ChangeEmail(ctx, req.GetUserId(), req.GetNewEmail(), req.GetCurrentPassword())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.ChangeEmailResponse{User: toProtoUser(u, true)}, nil
}

func (s *Server) ChangePassword(ctx context.Context, req *identityv1.ChangePasswordRequest) (*identityv1.ChangePasswordResponse, error) {
	if err := s.svc.ChangePassword(ctx, req.GetUserId(), req.GetCurrentPassword(), req.GetNewPassword(), req.GetCurrentSessionId()); err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.ChangePasswordResponse{}, nil
}

func (s *Server) DeleteAccount(ctx context.Context, req *identityv1.DeleteAccountRequest) (*identityv1.DeleteAccountResponse, error) {
	if err := s.svc.DeleteAccount(ctx, req.GetUserId(), req.GetPassword()); err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.DeleteAccountResponse{}, nil
}

func (s *Server) ListUsers(ctx context.Context, req *identityv1.ListUsersRequest) (*identityv1.ListUsersResponse, error) {
	page, limit := 1, 20
	if p := req.GetPagination(); p != nil {
		if p.GetPage() > 0 {
			page = int(p.GetPage())
		}
		if p.GetLimit() > 0 && p.GetLimit() <= 100 {
			limit = int(p.GetLimit())
		}
	}
	users, total, err := s.svc.ListUsers(ctx, domain.ListUsersFilter{
		Page:        page,
		Limit:       limit,
		Search:      req.GetSearch(),
		SearchEmail: req.GetIncludeEmail(),
		SortBy:      req.GetSortBy(),
		SortDesc:    req.GetSortDesc(),
	})
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	items := make([]*identityv1.User, 0, len(users))
	for i := range users {
		items = append(items, toProtoUser(&users[i], req.GetIncludeEmail()))
	}
	totalPages := int32(math.Ceil(float64(total) / float64(limit)))
	return &identityv1.ListUsersResponse{
		Users: items,
		Pagination: &commonv1.PaginationResponse{
			Page:       int32(page),
			Limit:      int32(limit),
			Total:      total,
			TotalPages: totalPages,
		},
	}, nil
}

func (s *Server) GetUserByID(ctx context.Context, req *identityv1.GetUserByIDRequest) (*identityv1.GetUserByIDResponse, error) {
	u, err := s.svc.GetUserByID(ctx, req.GetUserId())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.GetUserByIDResponse{User: toProtoUser(u, req.GetIncludeEmail())}, nil
}

func (s *Server) AdminCreateUser(ctx context.Context, req *identityv1.AdminCreateUserRequest) (*identityv1.AdminCreateUserResponse, error) {
	u, err := s.svc.AdminCreateUser(ctx, req.GetName(), req.GetEmail(), req.GetPassword(), fromProtoRole(req.GetRole()))
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.AdminCreateUserResponse{User: toProtoUser(u, true)}, nil
}

func (s *Server) AdminUpdateUser(ctx context.Context, req *identityv1.AdminUpdateUserRequest) (*identityv1.AdminUpdateUserResponse, error) {
	var rolePtr *string
	if req.Role != nil {
		r := fromProtoRole(*req.Role)
		rolePtr = &r
	}
	u, err := s.svc.AdminUpdateUser(ctx, service.AdminUpdateUserInput{
		UserID:      req.GetUserId(),
		Name:        req.Name,
		Email:       req.Email,
		Description: req.Description,
		Role:        rolePtr,
		IsBlock:     req.IsBlock,
	})
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.AdminUpdateUserResponse{User: toProtoUser(u, true)}, nil
}

func (s *Server) AdminSetUserBlock(ctx context.Context, req *identityv1.AdminSetUserBlockRequest) (*identityv1.AdminSetUserBlockResponse, error) {
	u, err := s.svc.AdminSetUserBlock(ctx, req.GetUserId(), req.GetIsBlock())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.AdminSetUserBlockResponse{User: toProtoUser(u, true)}, nil
}

func (s *Server) AdminDeleteUser(ctx context.Context, req *identityv1.AdminDeleteUserRequest) (*identityv1.AdminDeleteUserResponse, error) {
	if err := s.svc.AdminDeleteUser(ctx, req.GetUserId()); err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.AdminDeleteUserResponse{}, nil
}

func (s *InternalServer) GetUsersByIDs(ctx context.Context, req *identityv1.GetUsersByIDsRequest) (*identityv1.GetUsersByIDsResponse, error) {
	users, err := s.svc.GetUsersByIDs(ctx, req.GetUserIds())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	out := make(map[string]*identityv1.UserSummary, len(users))
	for id, u := range users {
		out[id] = &identityv1.UserSummary{
			Id:          u.ID,
			Name:        u.Name,
			Description: u.Description,
			AvatarUrl:   u.AvatarURL,
			Role:        toProtoRole(u.Role),
			IsBlock:     u.IsBlock,
		}
	}
	return &identityv1.GetUsersByIDsResponse{Users: out}, nil
}

func (s *InternalServer) CheckUserAccess(ctx context.Context, req *identityv1.CheckUserAccessRequest) (*identityv1.CheckUserAccessResponse, error) {
	access, err := s.svc.CheckUserAccess(ctx, req.GetUserId(), req.GetSessionId())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &identityv1.CheckUserAccessResponse{
		Exists:        access.Exists,
		IsBlock:       access.IsBlock,
		Role:          toProtoRole(access.Role),
		SessionActive: access.SessionActive,
	}, nil
}

func toClientMeta(m *identityv1.ClientMeta) domain.ClientMeta {
	if m == nil {
		return domain.ClientMeta{}
	}
	return domain.ClientMeta{IP: m.GetIp(), UserAgent: m.GetUserAgent()}
}

func toProtoUser(u *domain.User, includePrivate bool) *identityv1.User {
	email := ""
	twoFactor := identityv1.TwoFactorMethod_TWO_FACTOR_METHOD_UNSPECIFIED
	if includePrivate {
		email = u.Email
		twoFactor = toProto2FA(u.TwoFactorMethod)
	}
	return &identityv1.User{
		Id:              u.ID,
		Name:            u.Name,
		Description:     u.Description,
		AvatarUrl:       u.AvatarURL,
		Email:           email,
		Role:            toProtoRole(u.Role),
		IsBlock:         u.IsBlock,
		TwoFactorMethod: twoFactor,
		LastVisitAt:     timestamppb.New(u.LastVisitAt),
		CreatedAt:       timestamppb.New(u.CreatedAt),
		UpdatedAt:       timestamppb.New(u.UpdatedAt),
	}
}

func toProtoRole(r string) identityv1.UserRole {
	if r == domain.RoleAdmin {
		return identityv1.UserRole_USER_ROLE_ADMIN
	}
	return identityv1.UserRole_USER_ROLE_USER
}

func fromProtoRole(r identityv1.UserRole) string {
	switch r {
	case identityv1.UserRole_USER_ROLE_ADMIN:
		return domain.RoleAdmin
	case identityv1.UserRole_USER_ROLE_USER:
		return domain.RoleUser
	default:
		return ""
	}
}

func toProtoTokens(t *domain.AuthTokens) *identityv1.AuthTokens {
	return &identityv1.AuthTokens{
		AccessToken:      t.AccessToken,
		RefreshToken:     t.RefreshToken,
		SessionId:        t.SessionID,
		AccessExpiresAt:  timestamppb.New(t.AccessExpiresAt),
		RefreshExpiresAt: timestamppb.New(t.RefreshExpiresAt),
	}
}

func toProto2FA(m string) identityv1.TwoFactorMethod {
	switch m {
	case domain.TwoFactorEmail:
		return identityv1.TwoFactorMethod_TWO_FACTOR_METHOD_EMAIL
	case domain.TwoFactorTOTP:
		return identityv1.TwoFactorMethod_TWO_FACTOR_METHOD_TOTP
	default:
		return identityv1.TwoFactorMethod_TWO_FACTOR_METHOD_NONE
	}
}

func fromProto2FA(m identityv1.TwoFactorMethod) string {
	switch m {
	case identityv1.TwoFactorMethod_TWO_FACTOR_METHOD_EMAIL:
		return domain.TwoFactorEmail
	case identityv1.TwoFactorMethod_TWO_FACTOR_METHOD_TOTP:
		return domain.TwoFactorTOTP
	default:
		return domain.TwoFactorNone
	}
}
