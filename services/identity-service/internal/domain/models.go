package domain

import "time"

const (
	TwoFactorNone  = "none"
	TwoFactorEmail = "email"
	TwoFactorTOTP  = "totp"

	RoleUser  = "user"
	RoleAdmin = "admin"
)

type User struct {
	ID              string
	Name            string
	Description     *string
	AvatarURL       *string
	AvatarMediaID   *string
	Email           string
	PasswordHash    string
	Role            string
	IsBlock         bool
	TwoFactorMethod string
	TOTPSecretEnc   *string
	LastVisitAt     time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type UserSummary struct {
	ID          string
	Name        string
	Description *string
	AvatarURL   *string
	Role        string
	IsBlock     bool
}

type UserAccess struct {
	Exists        bool
	IsBlock       bool
	Role          string
	SessionActive bool
}

type Session struct {
	ID               string
	UserID           string
	RefreshTokenHash string
	IP               string
	UserAgent        string
	DeviceName       string
	LastUsedAt       time.Time
	ExpiresAt        time.Time
	RevokedAt        *time.Time
	CreatedAt        time.Time
}

type ClientMeta struct {
	IP        string
	UserAgent string
}

type AuthTokens struct {
	AccessToken      string
	RefreshToken     string
	SessionID        string
	AccessExpiresAt  time.Time
	RefreshExpiresAt time.Time
}

type ListUsersFilter struct {
	Page        int
	Limit       int
	Search      string
	SearchEmail bool
	SortBy      string
	SortDesc    bool
}

type ProfilePatch struct {
	Name          *string
	SetDesc       bool
	Description   *string
	SetAvatar     bool
	AvatarURL     *string
	AvatarMediaID *string
}

type AdminUserPatch struct {
	Name        *string
	Email       *string
	SetDesc     bool
	Description *string
	Role        *string
	IsBlock     *bool
}
