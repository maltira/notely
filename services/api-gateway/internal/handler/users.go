package handler

import (
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/maltira/notely/pkg/apperr"
	"github.com/maltira/notely/pkg/logger"
	identityv1 "github.com/maltira/notely/proto/gen/go/identity/v1"
	subscriptionv1 "github.com/maltira/notely/proto/gen/go/subscription/v1"
	"github.com/maltira/notely/services/api-gateway/internal/middleware"
)

type AuthorListItemDTO struct {
	UserDTO
	IsSubscribed bool `json:"is_subscribed"`
}

type AuthorWithStatsDTO struct {
	UserDTO
	FollowersCount int64 `json:"followers_count"`
	FollowingCount int64 `json:"following_count"`
	IsSubscribed   bool  `json:"is_subscribed"`
}

type UsersHandler struct {
	identity identityv1.IdentityServiceClient
	subs     subscriptionv1.SubscriptionServiceClient
	timeout  time.Duration
	log      *slog.Logger
}

func NewUsersHandler(identity identityv1.IdentityServiceClient, subs subscriptionv1.SubscriptionServiceClient, timeout time.Duration, log *slog.Logger) *UsersHandler {
	if log == nil {
		log = slog.Default()
	}
	return &UsersHandler{identity: identity, subs: subs, timeout: timeout, log: log}
}

func (h *UsersHandler) ListAuthors(c *gin.Context) {
	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.identity.ListUsers(ctx, &identityv1.ListUsersRequest{
		Pagination:   parsePagination(c),
		Search:       c.Query("search"),
		SortBy:       c.DefaultQuery("sort_by", "name"),
		SortDesc:     c.Query("sort_desc") == "true",
		IncludeEmail: false,
	})
	if err != nil {
		writeError(c, err)
		return
	}

	var subMap map[string]bool
	viewerID := c.GetString(middleware.CtxUserID)
	if viewerID != "" && h.subs != nil && len(resp.GetUsers()) > 0 {
		ids := make([]string, 0, len(resp.GetUsers()))
		for _, u := range resp.GetUsers() {
			ids = append(ids, u.GetId())
		}
		if sResp, err := h.subs.CheckBatchSubscribed(ctx, &subscriptionv1.CheckBatchSubscribedRequest{
			UserId:    viewerID,
			TargetIds: ids,
		}); err != nil {
			logger.FromContext(ctx, h.log).Warn("failed to enrich author subscriptions", slog.String("error", err.Error()))
		} else {
			subMap = sResp.GetSubscribed()
		}
	}

	authors := make([]AuthorListItemDTO, 0, len(resp.GetUsers()))
	for _, u := range resp.GetUsers() {
		authors = append(authors, AuthorListItemDTO{
			UserDTO:      mapUser(u, false),
			IsSubscribed: subMap[u.GetId()],
		})
	}
	c.JSON(http.StatusOK, gin.H{
		"authors":    authors,
		"pagination": mapPagination(resp.GetPagination()),
	})
}

func (h *UsersHandler) GetAuthorByID(c *gin.Context) {
	parsed, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный UUID автора"))
		return
	}
	id := parsed.String()

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.identity.GetUserByID(ctx, &identityv1.GetUserByIDRequest{
		UserId:       id,
		IncludeEmail: false,
	})
	if err != nil {
		writeError(c, err)
		return
	}

	author := AuthorWithStatsDTO{UserDTO: mapUser(resp.GetUser(), false)}
	if h.subs != nil {
		var (
			wg             sync.WaitGroup
			followersCount int64
			followingCount int64
			isSubscribed   bool
		)
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, err := h.subs.GetStats(ctx, &subscriptionv1.GetStatsRequest{UserId: id})
			if err != nil {
				logger.FromContext(ctx, h.log).Warn("failed to fetch author subscription stats", slog.String("author_id", id), slog.String("error", err.Error()))
				return
			}
			followersCount = st.GetFollowersCount()
			followingCount = st.GetFollowingCount()
		}()

		if viewerID := c.GetString(middleware.CtxUserID); viewerID != "" && viewerID != id {
			wg.Add(1)
			go func() {
				defer wg.Done()
				subResp, err := h.subs.CheckBatchSubscribed(ctx, &subscriptionv1.CheckBatchSubscribedRequest{
					UserId:    viewerID,
					TargetIds: []string{id},
				})
				if err != nil {
					logger.FromContext(ctx, h.log).Warn("failed to check subscription status for author", slog.String("author_id", id), slog.String("error", err.Error()))
					return
				}
				isSubscribed = subResp.GetSubscribed()[id]
			}()
		}
		wg.Wait()
		author.FollowersCount = followersCount
		author.FollowingCount = followingCount
		author.IsSubscribed = isSubscribed
	}
	c.JSON(http.StatusOK, gin.H{"author": author})
}

func (h *UsersHandler) AdminListUsers(c *gin.Context) {
	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.identity.ListUsers(ctx, &identityv1.ListUsersRequest{
		Pagination:   parsePagination(c),
		Search:       c.Query("search"),
		SortBy:       c.DefaultQuery("sort_by", "created_at"),
		SortDesc:     c.Query("sort_desc") == "true",
		IncludeEmail: true,
	})
	if err != nil {
		writeError(c, err)
		return
	}

	users := make([]UserDTO, 0, len(resp.GetUsers()))
	for _, u := range resp.GetUsers() {
		users = append(users, mapUser(u, true))
	}
	c.JSON(http.StatusOK, gin.H{
		"users":      users,
		"pagination": mapPagination(resp.GetPagination()),
	})
}

type adminCreateUserReq struct {
	Name     string `json:"name" binding:"required"`
	Email    string `json:"email" binding:"required"`
	Password string `json:"password" binding:"required"`
	Role     string `json:"role"`
}

func (h *UsersHandler) AdminCreateUser(c *gin.Context) {
	var req adminCreateUserReq
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Переданы некорректные данные"))
		return
	}
	roleProto := identityv1.UserRole_USER_ROLE_USER
	if strings.TrimSpace(req.Role) != "" {
		r, ok := toProtoRole(req.Role)
		if !ok {
			writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Роль должна быть user или admin"))
			return
		}
		roleProto = r
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.identity.AdminCreateUser(ctx, &identityv1.AdminCreateUserRequest{
		Name:     req.Name,
		Email:    req.Email,
		Password: req.Password,
		Role:     roleProto,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"user": mapUser(resp.GetUser(), true)})
}

type adminUpdateUserReq struct {
	Name        *string `json:"name"`
	Email       *string `json:"email"`
	Description *string `json:"description"`
	Role        *string `json:"role"`
	IsBlock     *bool   `json:"is_block"`
}

func (h *UsersHandler) AdminUpdateUser(c *gin.Context) {
	parsed, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный UUID пользователя"))
		return
	}
	id := parsed.String()
	var req adminUpdateUserReq
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректные данные"))
		return
	}
	var roleProto *identityv1.UserRole
	if req.Role != nil && strings.TrimSpace(*req.Role) != "" {
		r, ok := toProtoRole(*req.Role)
		if !ok {
			writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Роль должна быть user или admin"))
			return
		}
		roleProto = &r
	}
	if id == c.GetString(middleware.CtxUserID) && ((req.IsBlock != nil && *req.IsBlock) || roleProto != nil) {
		writeError(c, apperr.PermissionDenied(apperr.ReasonForbidden, "Нельзя заблокировать самого себя или изменить собственную роль"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.identity.AdminUpdateUser(ctx, &identityv1.AdminUpdateUserRequest{
		UserId:      id,
		Name:        req.Name,
		Email:       req.Email,
		Description: req.Description,
		Role:        roleProto,
		IsBlock:     req.IsBlock,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"user": mapUser(resp.GetUser(), true)})
}

type adminBlockReq struct {
	IsBlock *bool `json:"is_block"`
}

func (h *UsersHandler) AdminSetUserBlock(c *gin.Context) {
	parsed, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный UUID пользователя"))
		return
	}
	id := parsed.String()
	var req adminBlockReq
	if err := c.ShouldBindJSON(&req); err != nil || req.IsBlock == nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Укажите булево поле is_block"))
		return
	}
	if id == c.GetString(middleware.CtxUserID) && *req.IsBlock {
		writeError(c, apperr.PermissionDenied(apperr.ReasonForbidden, "Нельзя заблокировать самого себя"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.identity.AdminSetUserBlock(ctx, &identityv1.AdminSetUserBlockRequest{
		UserId:  id,
		IsBlock: *req.IsBlock,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"user": mapUser(resp.GetUser(), true)})
}

func (h *UsersHandler) AdminDeleteUser(c *gin.Context) {
	parsed, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный UUID пользователя"))
		return
	}
	id := parsed.String()
	if id == c.GetString(middleware.CtxUserID) {
		writeError(c, apperr.PermissionDenied(apperr.ReasonForbidden, "Нельзя удалить самого себя через админ-панель"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	if _, err := h.identity.AdminDeleteUser(ctx, &identityv1.AdminDeleteUserRequest{UserId: id}); err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Пользователь удалён"})
}
