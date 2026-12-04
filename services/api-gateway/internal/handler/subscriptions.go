package handler

import (
	"context"
	"log/slog"
	"net/http"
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

type SubscriptionUserDTO struct {
	User         AuthorSummaryDTO `json:"user"`
	IsSubscribed bool             `json:"is_subscribed"`
	SubscribedAt time.Time        `json:"subscribed_at"`
}

type SubscriptionsHandler struct {
	subs       subscriptionv1.SubscriptionServiceClient
	idInternal identityv1.IdentityInternalServiceClient
	timeout    time.Duration
	log        *slog.Logger
}

func NewSubscriptionsHandler(
	subs subscriptionv1.SubscriptionServiceClient,
	idInternal identityv1.IdentityInternalServiceClient,
	timeout time.Duration,
	log *slog.Logger,
) *SubscriptionsHandler {
	if log == nil {
		log = slog.Default()
	}
	return &SubscriptionsHandler{
		subs:       subs,
		idInternal: idInternal,
		timeout:    timeout,
		log:        log,
	}
}

func (h *SubscriptionsHandler) Subscribe(c *gin.Context) {
	parsed, err := uuid.Parse(c.Param("target_id"))
	if err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный UUID автора"))
		return
	}
	targetID := parsed.String()
	userID := c.GetString(middleware.CtxUserID)
	if userID == targetID {
		writeError(c, apperr.InvalidArgument(apperr.ReasonSelfSubscribe, "Нельзя подписаться на самого себя"))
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
	parsed, err := uuid.Parse(c.Param("target_id"))
	if err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный UUID автора"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	if _, err := h.subs.Unsubscribe(ctx, &subscriptionv1.UnsubscribeRequest{
		UserId:   c.GetString(middleware.CtxUserID),
		TargetId: parsed.String(),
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
		if u := profiles[it.GetTargetId()]; u != nil {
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

	var (
		wg       sync.WaitGroup
		profiles map[string]*identityv1.UserSummary
		mutual   map[string]bool
	)
	if len(ids) > 0 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			profiles = h.fetchSummaries(ctx, ids)
		}()
		go func() {
			defer wg.Done()
			mResp, err := h.subs.CheckBatchSubscribed(ctx, &subscriptionv1.CheckBatchSubscribedRequest{
				UserId:    userID,
				TargetIds: ids,
			})
			if err != nil {
				logger.FromContext(ctx, h.log).Warn("failed to check mutual subscriptions", slog.String("error", err.Error()))
				return
			}
			mutual = mResp.GetSubscribed()
		}()
		wg.Wait()
	}

	items := make([]SubscriptionUserDTO, 0, len(resp.GetItems()))
	for _, it := range resp.GetItems() {
		summary := AuthorSummaryDTO{ID: it.GetUserId()}
		if u := profiles[it.GetUserId()]; u != nil {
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
		logger.FromContext(ctx, h.log).Warn("failed to enrich subscription user summaries", slog.String("error", err.Error()))
		return nil
	}
	return resp.GetUsers()
}
