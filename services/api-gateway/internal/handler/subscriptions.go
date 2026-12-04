package handler

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/maltira/notely/pkg/apperr"
	identityv1 "github.com/maltira/notely/proto/gen/go/identity/v1"
	subscriptionv1 "github.com/maltira/notely/proto/gen/go/subscription/v1"
	"github.com/maltira/notely/services/api-gateway/internal/middleware"
)

type SubscriptionUserDTO struct {
	User         AuthorSummaryDTO `json:"user"`
	IsSubscribed bool             `json:"is_subscribed"`
	SubscribedAt time.Time        `json:"subscribed_at"`
}

type SubscriptionsHandler struct {
	subs       subscriptionv1.SubscriptionServiceClient
	idInternal identityv1.IdentityInternalServiceClient
	timeout    time.Duration
}

func NewSubscriptionsHandler(
	subs subscriptionv1.SubscriptionServiceClient,
	idInternal identityv1.IdentityInternalServiceClient,
	timeout time.Duration,
) *SubscriptionsHandler {
	return &SubscriptionsHandler{
		subs:       subs,
		idInternal: idInternal,
		timeout:    timeout,
	}
}

func (h *SubscriptionsHandler) Subscribe(c *gin.Context) {
	targetID := c.Param("target_id")
	if _, err := uuid.Parse(targetID); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный UUID автора"))
		return
	}
	userID := c.GetString(middleware.CtxUserID)
	if userID == targetID {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Нельзя подписаться на самого себя"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	// проверяем существование и статус целевого пользователя перед созданием подписки
	if h.idInternal != nil {
		access, err := h.idInternal.CheckUserAccess(ctx, &identityv1.CheckUserAccessRequest{UserId: targetID})
		if err != nil {
			writeError(c, err)
			return
		}
		if !access.GetExists() {
			writeError(c, apperr.NotFound(apperr.ReasonNotFound, "Пользователь не найден"))
			return
		}
		if access.GetIsBlock() {
			writeError(c, apperr.PermissionDenied(apperr.ReasonUserBlocked, "Нельзя подписаться на заблокированного пользователя"))
			return
		}
	}

	if _, err := h.subs.Subscribe(ctx, &subscriptionv1.SubscribeRequest{
		UserId:   userID,
		TargetId: targetID,
	}); err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Подписка оформлена", "is_subscribed": true})
}

func (h *SubscriptionsHandler) Unsubscribe(c *gin.Context) {
	targetID := c.Param("target_id")
	if _, err := uuid.Parse(targetID); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный UUID автора"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	if _, err := h.subs.Unsubscribe(ctx, &subscriptionv1.UnsubscribeRequest{
		UserId:   c.GetString(middleware.CtxUserID),
		TargetId: targetID,
	}); err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Подписка отменена", "is_subscribed": false})
}

func (h *SubscriptionsHandler) ListMySubscriptions(c *gin.Context) {
	userID := c.GetString(middleware.CtxUserID)
	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.subs.ListSubscriptions(ctx, &subscriptionv1.ListSubscriptionsRequest{
		UserId:     userID,
		Pagination: parsePagination(c),
	})
	if err != nil {
		writeError(c, err)
		return
	}

	ids := make([]string, 0, len(resp.GetItems()))
	for _, it := range resp.GetItems() {
		ids = append(ids, it.GetTargetId())
	}
	profiles := h.fetchSummaries(ctx, ids)

	items := make([]SubscriptionUserDTO, 0, len(resp.GetItems()))
	for _, it := range resp.GetItems() {
		summary := AuthorSummaryDTO{ID: it.GetTargetId()}
		if u, ok := profiles[it.GetTargetId()]; ok {
			summary = *mapAuthorSummary(u)
		}
		items = append(items, SubscriptionUserDTO{
			User:         summary,
			IsSubscribed: true,
			SubscribedAt: it.GetCreatedAt().AsTime(),
		})
	}
	c.JSON(http.StatusOK, gin.H{
		"subscriptions": items,
		"pagination":    mapPagination(resp.GetPagination()),
	})
}

func (h *SubscriptionsHandler) ListMySubscribers(c *gin.Context) {
	userID := c.GetString(middleware.CtxUserID)
	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.subs.ListSubscribers(ctx, &subscriptionv1.ListSubscribersRequest{
		UserId:     userID,
		Pagination: parsePagination(c),
	})
	if err != nil {
		writeError(c, err)
		return
	}

	ids := make([]string, 0, len(resp.GetItems()))
	for _, it := range resp.GetItems() {
		ids = append(ids, it.GetUserId())
	}
	profiles := h.fetchSummaries(ctx, ids)

	var mutual map[string]bool
	if len(ids) > 0 {
		if mResp, err := h.subs.CheckBatchSubscribed(ctx, &subscriptionv1.CheckBatchSubscribedRequest{
			UserId:    userID,
			TargetIds: ids,
		}); err == nil {
			mutual = mResp.GetSubscribed()
		}
	}

	items := make([]SubscriptionUserDTO, 0, len(resp.GetItems()))
	for _, it := range resp.GetItems() {
		summary := AuthorSummaryDTO{ID: it.GetUserId()}
		if u, ok := profiles[it.GetUserId()]; ok {
			summary = *mapAuthorSummary(u)
		}
		items = append(items, SubscriptionUserDTO{
			User:         summary,
			IsSubscribed: mutual[it.GetUserId()],
			SubscribedAt: it.GetCreatedAt().AsTime(),
		})
	}
	c.JSON(http.StatusOK, gin.H{
		"subscribers": items,
		"pagination":  mapPagination(resp.GetPagination()),
	})
}

func (h *SubscriptionsHandler) fetchSummaries(ctx context.Context, ids []string) map[string]*identityv1.UserSummary {
	if h.idInternal == nil || len(ids) == 0 {
		return nil
	}
	resp, err := h.idInternal.GetUsersByIDs(ctx, &identityv1.GetUsersByIDsRequest{UserIds: ids})
	if err != nil {
		return nil
	}
	return resp.GetUsers()
}
