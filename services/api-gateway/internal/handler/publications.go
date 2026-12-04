package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/maltira/notely/pkg/apperr"
	"github.com/maltira/notely/pkg/logger"
	identityv1 "github.com/maltira/notely/proto/gen/go/identity/v1"
	mediav1 "github.com/maltira/notely/proto/gen/go/media/v1"
	publicationv1 "github.com/maltira/notely/proto/gen/go/publication/v1"
	subscriptionv1 "github.com/maltira/notely/proto/gen/go/subscription/v1"
	"github.com/maltira/notely/services/api-gateway/internal/middleware"
)

const (
	followingIDsPageLimit = 1000
	followingIDsMaxTotal  = 5000
)

type AuthorSummaryDTO struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
	AvatarURL   *string `json:"avatar_url,omitempty"`
	Role        string  `json:"role"`
	IsBlock     bool    `json:"is_block"`
}

type PublicationCategoryDTO struct {
	CategoryID   string `json:"category_id"`
	Name         string `json:"name"`
	DisplayOrder int32  `json:"display_order"`
}

type PublicationDTO struct {
	ID             string                   `json:"id"`
	UserID         string                   `json:"user_id"`
	Author         *AuthorSummaryDTO        `json:"author,omitempty"`
	Title          string                   `json:"title"`
	Content        json.RawMessage          `json:"content"`
	PlainText      string                   `json:"plain_text"`
	IsDraft        bool                     `json:"is_draft"`
	FavoritesCount int64                    `json:"favorites_count"`
	IsFavorite     bool                     `json:"is_favorite"`
	MediaIDs       []string                 `json:"media_ids"`
	Categories     []PublicationCategoryDTO `json:"categories"`
	CreatedAt      time.Time                `json:"created_at"`
	UpdatedAt      time.Time                `json:"updated_at"`
}

type CategoryDTO struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	PublicationsCount int64  `json:"publications_count"`
}

type CategoryGroupDTO struct {
	Letter     string        `json:"letter"`
	Categories []CategoryDTO `json:"categories"`
}

type PublicationsHandler struct {
	pubs          publicationv1.PublicationServiceClient
	subInternal   subscriptionv1.SubscriptionInternalServiceClient
	idInternal    identityv1.IdentityInternalServiceClient
	mediaInternal mediav1.MediaInternalServiceClient
	timeout       time.Duration
	log           *slog.Logger
}

func NewPublicationsHandler(
	pubs publicationv1.PublicationServiceClient,
	subInternal subscriptionv1.SubscriptionInternalServiceClient,
	idInternal identityv1.IdentityInternalServiceClient,
	mediaInternal mediav1.MediaInternalServiceClient,
	timeout time.Duration,
	log *slog.Logger,
) *PublicationsHandler {
	if log == nil {
		log = slog.Default()
	}
	return &PublicationsHandler{
		pubs:          pubs,
		subInternal:   subInternal,
		idInternal:    idInternal,
		mediaInternal: mediaInternal,
		timeout:       timeout,
		log:           log,
	}
}

func (h *PublicationsHandler) ListPublications(c *gin.Context) {
	catID := c.Query("category_id")
	if catID != "" {
		parsed, err := uuid.Parse(catID)
		if err != nil {
			writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный UUID в поле category_id"))
			return
		}
		catID = parsed.String()
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.pubs.ListPublications(ctx, &publicationv1.ListPublicationsRequest{
		Pagination:   parsePagination(c),
		Search:       c.Query("search"),
		CategoryId:   catID,
		CategoryName: c.Query("category"),
	})
	if err != nil {
		writeError(c, err)
		return
	}

	items := h.enrichPublications(ctx, resp.GetPublications(), c.GetString(middleware.CtxUserID), false)
	c.JSON(http.StatusOK, gin.H{
		"publications": items,
		"pagination":   mapPagination(resp.GetPagination()),
	})
}

func (h *PublicationsHandler) GetFollowingFeed(c *gin.Context) {
	userID := c.GetString(middleware.CtxUserID)
	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	var (
		authorIDs []string
		cursor    string
	)
	for len(authorIDs) < followingIDsMaxTotal {
		followingResp, err := h.subInternal.GetFollowingIDs(ctx, &subscriptionv1.GetFollowingIDsRequest{
			UserId: userID,
			Cursor: cursor,
			Limit:  followingIDsPageLimit,
		})
		if err != nil {
			writeError(c, err)
			return
		}
		authorIDs = append(authorIDs, followingResp.GetTargetIds()...)
		if !followingResp.GetHasMore() || followingResp.GetNextCursor() == "" {
			break
		}
		cursor = followingResp.GetNextCursor()
	}
	if len(authorIDs) > followingIDsMaxTotal {
		authorIDs = authorIDs[:followingIDsMaxTotal]
	}

	if len(authorIDs) == 0 {
		pg := parsePagination(c)
		c.JSON(http.StatusOK, gin.H{
			"publications": []PublicationDTO{},
			"pagination":   PaginationDTO{Page: pg.GetPage(), Limit: pg.GetLimit(), Total: 0, TotalPages: 0},
		})
		return
	}

	resp, err := h.pubs.ListPublicationsByAuthors(ctx, &publicationv1.ListPublicationsByAuthorsRequest{
		AuthorIds:  authorIDs,
		Pagination: parsePagination(c),
		Search:     c.Query("search"),
	})
	if err != nil {
		writeError(c, err)
		return
	}

	items := h.enrichPublications(ctx, resp.GetPublications(), userID, false)
	c.JSON(http.StatusOK, gin.H{
		"publications": items,
		"pagination":   mapPagination(resp.GetPagination()),
	})
}

func (h *PublicationsHandler) ListMyPublications(c *gin.Context) {
	h.listUserPubs(c, c.GetString(middleware.CtxUserID), false)
}

func (h *PublicationsHandler) ListMyDrafts(c *gin.Context) {
	h.listUserPubs(c, c.GetString(middleware.CtxUserID), true)
}

func (h *PublicationsHandler) ListAuthorPublications(c *gin.Context) {
	parsed, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный UUID автора"))
		return
	}
	h.listUserPubs(c, parsed.String(), false)
}

func (h *PublicationsHandler) listUserPubs(c *gin.Context, targetUserID string, isDraft bool) {
	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.pubs.ListPublicationsByUser(ctx, &publicationv1.ListPublicationsByUserRequest{
		UserId:     targetUserID,
		IsDraft:    isDraft,
		Pagination: parsePagination(c),
		Search:     c.Query("search"),
	})
	if err != nil {
		writeError(c, err)
		return
	}

	viewerID := c.GetString(middleware.CtxUserID)
	items := h.enrichPublications(ctx, resp.GetPublications(), viewerID, false)
	c.JSON(http.StatusOK, gin.H{
		"publications": items,
		"pagination":   mapPagination(resp.GetPagination()),
	})
}

func (h *PublicationsHandler) ListFavorites(c *gin.Context) {
	userID := c.GetString(middleware.CtxUserID)
	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.pubs.ListFavorites(ctx, &publicationv1.ListFavoritesRequest{
		UserId:     userID,
		Pagination: parsePagination(c),
		Search:     c.Query("search"),
	})
	if err != nil {
		writeError(c, err)
		return
	}

	items := h.enrichPublications(ctx, resp.GetPublications(), userID, true)
	c.JSON(http.StatusOK, gin.H{
		"publications": items,
		"pagination":   mapPagination(resp.GetPagination()),
	})
}

func (h *PublicationsHandler) GetPublication(c *gin.Context) {
	parsed, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный UUID публикации"))
		return
	}
	id := parsed.String()

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	req := &publicationv1.GetPublicationRequest{
		Id:      id,
		IsAdmin: c.GetString(middleware.CtxRole) == "admin",
	}
	if viewerID := c.GetString(middleware.CtxUserID); viewerID != "" {
		req.ViewerId = &viewerID
	}

	resp, err := h.pubs.GetPublication(ctx, req)
	if err != nil {
		writeError(c, err)
		return
	}

	items := h.enrichPublications(ctx, []*publicationv1.Publication{resp.GetPublication()}, c.GetString(middleware.CtxUserID), false)
	c.JSON(http.StatusOK, gin.H{"publication": items[0]})
}

type createPubReq struct {
	Title      string          `json:"title"`
	Content    json.RawMessage `json:"content"`
	IsDraft    bool            `json:"is_draft"`
	Categories []string        `json:"categories"`
	MediaIDs   []string        `json:"media_ids"`
}

func (h *PublicationsHandler) CreatePublication(c *gin.Context) {
	var req createPubReq
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректные данные публикации"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.pubs.CreatePublication(ctx, &publicationv1.CreatePublicationRequest{
		UserId:      c.GetString(middleware.CtxUserID),
		Title:       req.Title,
		ContentJson: req.Content,
		IsDraft:     req.IsDraft,
		Categories:  req.Categories,
		MediaIds:    req.MediaIDs,
	})
	if err != nil {
		writeError(c, err)
		return
	}

	pub := resp.GetPublication()
	if h.mediaInternal != nil && len(pub.GetMediaIds()) > 0 {
		mediaCtx, mediaCancel := grpcCtx(c, h.timeout)
		_, attachErr := h.mediaInternal.AttachMedia(mediaCtx, &mediav1.AttachMediaRequest{
			OwnerId:       pub.GetUserId(),
			EntityOwnerId: pub.GetUserId(),
			EntityId:      pub.GetId(),
			Purpose:       mediav1.MediaPurpose_MEDIA_PURPOSE_PUBLICATION,
			MediaIds:      pub.GetMediaIds(),
		})
		mediaCancel()
		if attachErr != nil {
			// компенсируем создание публикации при невалидных или чужих media_ids
			delCtx, delCancel := grpcCtx(c, h.timeout)
			if _, delErr := h.pubs.DeletePublication(delCtx, &publicationv1.DeletePublicationRequest{
				Id:      pub.GetId(),
				ActorId: pub.GetUserId(),
			}); delErr != nil {
				logger.FromContext(delCtx, h.log).Error("failed to compensate publication after attach media error",
					slog.String("publication_id", pub.GetId()),
					slog.String("error", delErr.Error()),
				)
			}
			delCancel()
			writeError(c, attachErr)
			return
		}
	}

	// только что созданная публикация не может быть в избранном, пропускаем лишний CheckFavoritesBatch
	items := h.enrichPublications(ctx, []*publicationv1.Publication{pub}, "", false)
	c.JSON(http.StatusCreated, gin.H{"publication": items[0]})
}

type updatePubReq struct {
	Title      *string          `json:"title"`
	Content    *json.RawMessage `json:"content"`
	IsDraft    *bool            `json:"is_draft"`
	Categories *[]string        `json:"categories"`
	MediaIDs   *[]string        `json:"media_ids"`
	IsAutosave bool             `json:"is_autosave"`
}

func (h *PublicationsHandler) UpdatePublication(c *gin.Context) {
	parsed, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный UUID публикации"))
		return
	}
	id := parsed.String()

	var req updatePubReq
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректные данные обновления"))
		return
	}

	grpcReq := &publicationv1.UpdatePublicationRequest{
		Id:         id,
		ActorId:    c.GetString(middleware.CtxUserID),
		IsAdmin:    c.GetString(middleware.CtxRole) == "admin",
		Title:      req.Title,
		IsDraft:    req.IsDraft,
		IsAutosave: req.IsAutosave,
	}
	if req.Content != nil {
		grpcReq.ContentJson = *req.Content
	}
	if req.Categories != nil {
		grpcReq.ReplaceCategories = true
		grpcReq.Categories = *req.Categories
	}
	if req.MediaIDs != nil {
		grpcReq.ReplaceMedia = true
		grpcReq.MediaIds = *req.MediaIDs
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.pubs.UpdatePublication(ctx, grpcReq)
	if err != nil {
		writeError(c, err)
		return
	}
	pub := resp.GetPublication()
	actorID := c.GetString(middleware.CtxUserID)
	if h.mediaInternal != nil {
		if req.MediaIDs != nil && len(pub.GetMediaIds()) > 0 {
			attachCtx, attachCancel := grpcCtx(c, h.timeout)
			_, attachErr := h.mediaInternal.AttachMedia(attachCtx, &mediav1.AttachMediaRequest{
				OwnerId:       actorID,
				EntityOwnerId: pub.GetUserId(),
				EntityId:      pub.GetId(),
				Purpose:       mediav1.MediaPurpose_MEDIA_PURPOSE_PUBLICATION,
				MediaIds:      pub.GetMediaIds(),
			})
			attachCancel()
			if attachErr != nil {
				writeError(c, attachErr)
				return
			}
		}
		if detached := resp.GetDetachedMediaIds(); len(detached) > 0 {
			detachCtx, detachCancel := grpcCtx(c, h.timeout)
			if _, err := h.mediaInternal.DetachMedia(detachCtx, &mediav1.DetachMediaRequest{
				OwnerId:  pub.GetUserId(),
				EntityId: pub.GetId(),
				Purpose:  mediav1.MediaPurpose_MEDIA_PURPOSE_PUBLICATION,
				MediaIds: detached,
			}); err != nil {
				logger.FromContext(detachCtx, h.log).Warn("failed to detach removed publication media",
					slog.String("publication_id", pub.GetId()),
					slog.String("error", err.Error()),
				)
			}
			detachCancel()
		}
	}
	items := h.enrichPublications(ctx, []*publicationv1.Publication{pub}, actorID, false)
	c.JSON(http.StatusOK, gin.H{"publication": items[0]})
}

func (h *PublicationsHandler) DeletePublication(c *gin.Context) {
	parsed, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный UUID публикации"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	if _, err := h.pubs.DeletePublication(ctx, &publicationv1.DeletePublicationRequest{
		Id:      parsed.String(),
		ActorId: c.GetString(middleware.CtxUserID),
		IsAdmin: c.GetString(middleware.CtxRole) == "admin",
	}); err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Публикация удалена"})
}

func (h *PublicationsHandler) AddFavorite(c *gin.Context) {
	h.setFavorite(c, true)
}

func (h *PublicationsHandler) RemoveFavorite(c *gin.Context) {
	h.setFavorite(c, false)
}

func (h *PublicationsHandler) setFavorite(c *gin.Context, isFav bool) {
	parsed, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный UUID публикации"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.pubs.SetFavorite(ctx, &publicationv1.SetFavoriteRequest{
		UserId:        c.GetString(middleware.CtxUserID),
		PublicationId: parsed.String(),
		IsFavorite:    isFav,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"is_favorite":     resp.GetIsFavorite(),
		"favorites_count": resp.GetFavoritesCount(),
	})
}

func (h *PublicationsHandler) ListCategories(c *gin.Context) {
	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.pubs.ListCategories(ctx, &publicationv1.ListCategoriesRequest{
		Search: c.Query("search"),
	})
	if err != nil {
		writeError(c, err)
		return
	}

	groups := make([]CategoryGroupDTO, 0, len(resp.GetGroups()))
	for _, g := range resp.GetGroups() {
		cats := make([]CategoryDTO, 0, len(g.GetCategories()))
		for _, cat := range g.GetCategories() {
			cats = append(cats, CategoryDTO{
				ID:                cat.GetId(),
				Name:              cat.GetName(),
				PublicationsCount: cat.GetPublicationsCount(),
			})
		}
		groups = append(groups, CategoryGroupDTO{
			Letter:     g.GetLetter(),
			Categories: cats,
		})
	}
	c.JSON(http.StatusOK, gin.H{"groups": groups})
}

func (h *PublicationsHandler) enrichPublications(ctx context.Context, pubs []*publicationv1.Publication, viewerID string, allFavorited bool) []PublicationDTO {
	if len(pubs) == 0 {
		return []PublicationDTO{}
	}

	userIDSet := make(map[string]struct{}, len(pubs))
	pubIDs := make([]string, 0, len(pubs))
	for _, p := range pubs {
		userIDSet[p.GetUserId()] = struct{}{}
		pubIDs = append(pubIDs, p.GetId())
	}
	userIDs := make([]string, 0, len(userIDSet))
	for uid := range userIDSet {
		userIDs = append(userIDs, uid)
	}

	var (
		wg      sync.WaitGroup
		authors map[string]*identityv1.UserSummary
		favMap  map[string]bool
	)

	if h.idInternal != nil && len(userIDs) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := h.idInternal.GetUsersByIDs(ctx, &identityv1.GetUsersByIDsRequest{UserIds: userIDs})
			if err != nil {
				logger.FromContext(ctx, h.log).Warn("failed to enrich publication authors", slog.String("error", err.Error()))
				return
			}
			authors = resp.GetUsers()
		}()
	}

	if !allFavorited && viewerID != "" && h.pubs != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := h.pubs.CheckFavoritesBatch(ctx, &publicationv1.CheckFavoritesBatchRequest{
				UserId:         viewerID,
				PublicationIds: pubIDs,
			})
			if err != nil {
				logger.FromContext(ctx, h.log).Warn("failed to enrich publication favorites", slog.String("error", err.Error()))
				return
			}
			favMap = resp.GetFavorites()
		}()
	}
	wg.Wait()

	out := make([]PublicationDTO, 0, len(pubs))
	for _, p := range pubs {
		cats := make([]PublicationCategoryDTO, 0, len(p.GetCategories()))
		for _, cat := range p.GetCategories() {
			cats = append(cats, PublicationCategoryDTO{
				CategoryID:   cat.GetCategoryId(),
				Name:         cat.GetName(),
				DisplayOrder: cat.GetDisplayOrder(),
			})
		}
		mediaIDs := p.GetMediaIds()
		if mediaIDs == nil {
			mediaIDs = []string{}
		}
		content := json.RawMessage(p.GetContentJson())
		if len(content) == 0 {
			content = json.RawMessage(`{"type":"doc","content":[]}`)
		}
		dto := PublicationDTO{
			ID:             p.GetId(),
			UserID:         p.GetUserId(),
			Title:          p.GetTitle(),
			Content:        content,
			PlainText:      p.GetPlainText(),
			IsDraft:        p.GetIsDraft(),
			FavoritesCount: p.GetFavoritesCount(),
			IsFavorite:     allFavorited || favMap[p.GetId()],
			MediaIDs:       mediaIDs,
			Categories:     cats,
			CreatedAt:      p.GetCreatedAt().AsTime(),
			UpdatedAt:      p.GetUpdatedAt().AsTime(),
		}
		if a := authors[p.GetUserId()]; a != nil {
			dto.Author = mapAuthorSummary(a)
		}
		out = append(out, dto)
	}
	return out
}

func mapAuthorSummary(u *identityv1.UserSummary) *AuthorSummaryDTO {
	if u == nil {
		return nil
	}
	return &AuthorSummaryDTO{
		ID:          u.GetId(),
		Name:        u.GetName(),
		Description: u.Description,
		AvatarURL:   u.AvatarUrl,
		Role:        mapRole(u.GetRole()),
		IsBlock:     u.GetIsBlock(),
	}
}
