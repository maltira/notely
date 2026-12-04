package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/maltira/notely/pkg/apperr"
	"github.com/maltira/notely/pkg/kafka"
	"github.com/maltira/notely/pkg/logger"
	"github.com/maltira/notely/services/publication-service/internal/domain"
	"github.com/maltira/notely/services/publication-service/internal/repository"
	"github.com/maltira/notely/services/publication-service/internal/tiptap"
)

const (
	maxTitleRunes       = 200
	maxCategoriesPerPub = 4
	maxCategoryRunes    = 40
	maxMediaPerPub      = 50
)

type PublicationRepository interface {
	CreatePublication(ctx context.Context, p *domain.Publication, categoryNames []string) (*domain.Publication, error)
	UpdatePublication(ctx context.Context, id, actorID string, isAdmin bool, patch domain.UpdatePatch) (*repository.UpdateResult, error)
	DeletePublication(ctx context.Context, id, actorID string, isAdmin bool) (*repository.DeletedPublication, error)
	GetPublicationByID(ctx context.Context, id string) (*domain.Publication, error)
	ListPublications(ctx context.Context, f domain.ListFilter) ([]domain.Publication, int64, error)
	ListPublicationsByAuthors(ctx context.Context, authorIDs []string, page, limit int, search string) ([]domain.Publication, int64, error)
	ListPublicationsByUser(ctx context.Context, userID string, isDraft bool, page, limit int, search string) ([]domain.Publication, int64, error)
	ListCategories(ctx context.Context, search string) ([]domain.Category, error)
	SetFavorite(ctx context.Context, userID, pubID string, isFavorite bool) (*repository.FavoriteResult, error)
	CheckFavoritesBatch(ctx context.Context, userID string, pubIDs []string) (map[string]bool, error)
	ListFavorites(ctx context.Context, userID string, page, limit int, search string) ([]domain.Publication, int64, error)
	DeleteByUserID(ctx context.Context, userID string) ([]repository.DeletedPublication, error)
}

type EventPublisher interface {
	Publish(ctx context.Context, topic, key string, event any) error
}

type PublicationService struct {
	repo      PublicationRepository
	publisher EventPublisher
	log       *slog.Logger
}

func NewPublicationService(repo PublicationRepository, publisher EventPublisher, log *slog.Logger) *PublicationService {
	return &PublicationService{
		repo:      repo,
		publisher: publisher,
		log:       log,
	}
}

type CreateInput struct {
	UserID      string
	Title       string
	ContentJSON []byte
	IsDraft     bool
	Categories  []string
	MediaIDs    []string
}

func (s *PublicationService) CreatePublication(ctx context.Context, in CreateInput) (*domain.Publication, error) {
	if err := validateUUID(in.UserID, "user_id"); err != nil {
		return nil, err
	}
	title := strings.TrimSpace(in.Title)
	if err := validateTitle(title, in.IsDraft); err != nil {
		return nil, err
	}
	contentJSON, plainText, err := tiptap.ValidateAndExtractPlainText(in.ContentJSON)
	if err != nil {
		return nil, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный формат содержимого публикации")
	}
	if !in.IsDraft && plainText == "" && len(in.MediaIDs) == 0 {
		return nil, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Публикация не может быть пустой")
	}

	cats, err := normalizeCategories(in.Categories)
	if err != nil {
		return nil, err
	}
	mediaIDs, err := normalizeMediaIDs(in.MediaIDs)
	if err != nil {
		return nil, err
	}

	created, err := s.repo.CreatePublication(ctx, &domain.Publication{
		UserID:      in.UserID,
		Title:       title,
		ContentJSON: contentJSON,
		PlainText:   plainText,
		IsDraft:     in.IsDraft,
		MediaIDs:    mediaIDs,
	}, cats)
	if err != nil {
		return nil, apperr.Internal("Не удалось создать публикацию", err)
	}

	if !created.IsDraft {
		s.publishPublished(ctx, created)
	}
	return created, nil
}

type UpdateInput struct {
	ID                string
	ActorID           string
	IsAdmin           bool
	Title             *string
	ContentJSON       []byte
	HasContent        bool
	IsDraft           *bool
	ReplaceCategories bool
	Categories        []string
	ReplaceMedia      bool
	MediaIDs          []string
	IsAutosave        bool
}

func (s *PublicationService) UpdatePublication(ctx context.Context, in UpdateInput) (*domain.Publication, []string, error) {
	if err := validateUUID(in.ID, "id"); err != nil {
		return nil, nil, err
	}
	if err := validateUUID(in.ActorID, "actor_id"); err != nil {
		return nil, nil, err
	}

	var patch domain.UpdatePatch
	if in.Title != nil {
		t := strings.TrimSpace(*in.Title)
		allowEmpty := in.IsAutosave || (in.IsDraft != nil && *in.IsDraft)
		if err := validateTitle(t, allowEmpty); err != nil {
			return nil, nil, err
		}
		patch.Title = &t
	}
	if in.HasContent {
		contentJSON, plainText, err := tiptap.ValidateAndExtractPlainText(in.ContentJSON)
		if err != nil {
			return nil, nil, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный формат содержимого публикации")
		}
		patch.ContentJSON = contentJSON
		patch.PlainText = &plainText
	}
	// автосохранение не может случайно опубликовать черновик
	if in.IsDraft != nil && !in.IsAutosave {
		patch.IsDraft = in.IsDraft
	}
	if in.ReplaceCategories {
		cats, err := normalizeCategories(in.Categories)
		if err != nil {
			return nil, nil, err
		}
		patch.ReplaceCategories = true
		patch.Categories = cats
	}
	if in.ReplaceMedia {
		mediaIDs, err := normalizeMediaIDs(in.MediaIDs)
		if err != nil {
			return nil, nil, err
		}
		patch.ReplaceMedia = true
		patch.MediaIDs = mediaIDs
	}

	res, err := s.repo.UpdatePublication(ctx, in.ID, in.ActorID, in.IsAdmin, patch)
	if err != nil {
		return nil, nil, mapRepoErr(err)
	}

	if res.PublishedNow && !in.IsAutosave {
		s.publishPublished(ctx, res.Publication)
	}
	return res.Publication, res.DetachedMediaIDs, nil
}

func (s *PublicationService) DeletePublication(ctx context.Context, id, actorID string, isAdmin bool) error {
	if err := validateUUID(id, "id"); err != nil {
		return err
	}
	if err := validateUUID(actorID, "actor_id"); err != nil {
		return err
	}
	deleted, err := s.repo.DeletePublication(ctx, id, actorID, isAdmin)
	if err != nil {
		return mapRepoErr(err)
	}
	s.publishDeleted(ctx, deleted)
	return nil
}

func (s *PublicationService) GetPublication(ctx context.Context, id string, viewerID *string, isAdmin bool) (*domain.Publication, error) {
	if err := validateUUID(id, "id"); err != nil {
		return nil, err
	}
	pub, err := s.repo.GetPublicationByID(ctx, id)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if pub.IsDraft {
		isOwner := viewerID != nil && *viewerID == pub.UserID
		if !isOwner && !isAdmin {
			return nil, apperr.NotFound(apperr.ReasonNotFound, "Публикация не найдена")
		}
	}
	return pub, nil
}

func (s *PublicationService) ListPublications(ctx context.Context, f domain.ListFilter) ([]domain.Publication, int64, error) {
	f.Page, f.Limit = normalizePagination(f.Page, f.Limit)
	if f.CategoryID != "" {
		if err := validateUUID(f.CategoryID, "category_id"); err != nil {
			return nil, 0, err
		}
	}
	pubs, total, err := s.repo.ListPublications(ctx, f)
	if err != nil {
		return nil, 0, apperr.Internal("Не удалось получить ленту публикаций", err)
	}
	return pubs, total, nil
}

func (s *PublicationService) ListPublicationsByAuthors(ctx context.Context, authorIDs []string, page, limit int, search string) ([]domain.Publication, int64, error) {
	page, limit = normalizePagination(page, limit)
	valid := make([]string, 0, len(authorIDs))
	for _, id := range authorIDs {
		if _, err := uuid.Parse(id); err == nil {
			valid = append(valid, id)
		}
	}
	if len(valid) == 0 {
		return []domain.Publication{}, 0, nil
	}
	pubs, total, err := s.repo.ListPublicationsByAuthors(ctx, valid, page, limit, search)
	if err != nil {
		return nil, 0, apperr.Internal("Не удалось получить ленту подписок", err)
	}
	return pubs, total, nil
}

func (s *PublicationService) ListPublicationsByUser(ctx context.Context, userID string, isDraft bool, page, limit int, search string) ([]domain.Publication, int64, error) {
	if err := validateUUID(userID, "user_id"); err != nil {
		return nil, 0, err
	}
	page, limit = normalizePagination(page, limit)
	pubs, total, err := s.repo.ListPublicationsByUser(ctx, userID, isDraft, page, limit, search)
	if err != nil {
		return nil, 0, apperr.Internal("Не удалось получить публикации пользователя", err)
	}
	return pubs, total, nil
}

func (s *PublicationService) ListCategories(ctx context.Context, search string) ([]domain.CategoryGroup, error) {
	cats, err := s.repo.ListCategories(ctx, search)
	if err != nil {
		return nil, apperr.Internal("Не удалось получить категории", err)
	}
	return groupCategoriesByLetter(cats), nil
}

func (s *PublicationService) SetFavorite(ctx context.Context, userID, pubID string, isFavorite bool) (bool, int64, error) {
	if err := validateUUID(userID, "user_id"); err != nil {
		return false, 0, err
	}
	if err := validateUUID(pubID, "publication_id"); err != nil {
		return false, 0, err
	}
	res, err := s.repo.SetFavorite(ctx, userID, pubID, isFavorite)
	if err != nil {
		return false, 0, mapRepoErr(err)
	}

	if res.Changed && res.IsFavorite && res.AuthorID != userID && s.publisher != nil {
		env := kafka.NewEnvelope(
			kafka.TopicPublicationFavorited,
			logger.RequestIDFromContext(ctx),
			kafka.PublicationFavoritedPayload{
				PublicationID: pubID,
				AuthorID:      res.AuthorID,
				ActorID:       userID,
				Title:         res.Title,
			},
		)
		if err := s.publisher.Publish(ctx, kafka.TopicPublicationFavorited, res.AuthorID, env); err != nil {
			logger.FromContext(ctx, s.log).Error("failed to publish publication.favorited event",
				slog.String("publication_id", pubID),
				slog.String("error", err.Error()),
			)
		}
	}
	return res.IsFavorite, res.FavoritesCount, nil
}

func (s *PublicationService) CheckFavoritesBatch(ctx context.Context, userID string, pubIDs []string) (map[string]bool, error) {
	if err := validateUUID(userID, "user_id"); err != nil {
		return nil, err
	}
	valid := make([]string, 0, len(pubIDs))
	for _, id := range pubIDs {
		if _, err := uuid.Parse(id); err == nil {
			valid = append(valid, id)
		}
	}
	res, err := s.repo.CheckFavoritesBatch(ctx, userID, valid)
	if err != nil {
		return nil, apperr.Internal("Не удалось проверить избранное", err)
	}
	return res, nil
}

func (s *PublicationService) ListFavorites(ctx context.Context, userID string, page, limit int, search string) ([]domain.Publication, int64, error) {
	if err := validateUUID(userID, "user_id"); err != nil {
		return nil, 0, err
	}
	page, limit = normalizePagination(page, limit)
	pubs, total, err := s.repo.ListFavorites(ctx, userID, page, limit, search)
	if err != nil {
		return nil, 0, apperr.Internal("Не удалось получить избранные публикации", err)
	}
	return pubs, total, nil
}

func (s *PublicationService) HandleUserDeleted(ctx context.Context, userID string) error {
	if _, err := uuid.Parse(userID); err != nil {
		return nil
	}
	deleted, err := s.repo.DeleteByUserID(ctx, userID)
	if err != nil {
		return err
	}
	for i := range deleted {
		if len(deleted[i].MediaIDs) > 0 {
			s.publishDeleted(ctx, &deleted[i])
		}
	}
	return nil
}

func (s *PublicationService) publishPublished(ctx context.Context, pub *domain.Publication) {
	if s.publisher == nil {
		return
	}
	env := kafka.NewEnvelope(
		kafka.TopicPublicationPublished,
		logger.RequestIDFromContext(ctx),
		kafka.PublicationPublishedPayload{
			PublicationID: pub.ID,
			AuthorID:      pub.UserID,
			Title:         pub.Title,
		},
	)
	if err := s.publisher.Publish(ctx, kafka.TopicPublicationPublished, pub.UserID, env); err != nil {
		logger.FromContext(ctx, s.log).Error("failed to publish publication.published event",
			slog.String("publication_id", pub.ID),
			slog.String("error", err.Error()),
		)
	}
}

func (s *PublicationService) publishDeleted(ctx context.Context, del *repository.DeletedPublication) {
	if s.publisher == nil {
		return
	}
	env := kafka.NewEnvelope(
		kafka.TopicPublicationDeleted,
		logger.RequestIDFromContext(ctx),
		kafka.PublicationDeletedPayload{
			PublicationID: del.ID,
			AuthorID:      del.AuthorID,
			MediaIDs:      del.MediaIDs,
		},
	)
	if err := s.publisher.Publish(ctx, kafka.TopicPublicationDeleted, del.ID, env); err != nil {
		logger.FromContext(ctx, s.log).Error("failed to publish publication.deleted event",
			slog.String("publication_id", del.ID),
			slog.String("error", err.Error()),
		)
	}
}

func groupCategoriesByLetter(cats []domain.Category) []domain.CategoryGroup {
	byLetter := make(map[string][]domain.Category)
	for _, c := range cats {
		letter := "#"
		for _, r := range c.Name {
			if unicode.IsLetter(r) {
				letter = string(unicode.ToUpper(r))
			}
			break
		}
		byLetter[letter] = append(byLetter[letter], c)
	}
	letters := make([]string, 0, len(byLetter))
	for l := range byLetter {
		letters = append(letters, l)
	}
	sort.Strings(letters)
	groups := make([]domain.CategoryGroup, 0, len(letters))
	for _, l := range letters {
		groups = append(groups, domain.CategoryGroup{
			Letter:     l,
			Categories: byLetter[l],
		})
	}
	return groups
}

func validateUUID(val, field string) error {
	if _, err := uuid.Parse(val); err != nil {
		return apperr.InvalidArgument(apperr.ReasonInvalidArgument, fmt.Sprintf("Некорректный UUID в поле %s", field))
	}
	return nil
}

func validateTitle(title string, allowEmpty bool) error {
	runes := len([]rune(title))
	if runes == 0 && allowEmpty {
		return nil
	}
	if runes < 2 || runes > maxTitleRunes {
		return apperr.InvalidArgument(apperr.ReasonInvalidArgument, fmt.Sprintf("Заголовок должен быть от 2 до %d символов", maxTitleRunes))
	}
	return nil
}

func normalizeCategories(raw []string) ([]string, error) {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		name := strings.TrimSpace(item)
		if name == "" {
			continue
		}
		if len([]rune(name)) > maxCategoryRunes {
			return nil, apperr.InvalidArgument(apperr.ReasonInvalidArgument, fmt.Sprintf("Название категории не должно превышать %d символов", maxCategoryRunes))
		}
		lower := strings.ToLower(name)
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		out = append(out, name)
	}
	if len(out) > maxCategoriesPerPub {
		return nil, apperr.InvalidArgument(apperr.ReasonInvalidArgument, fmt.Sprintf("Можно указать не более %d категорий", maxCategoriesPerPub))
	}
	return out, nil
}

func normalizeMediaIDs(raw []string) ([]string, error) {
	if len(raw) > maxMediaPerPub {
		return nil, apperr.InvalidArgument(apperr.ReasonInvalidArgument, fmt.Sprintf("Слишком много медиафайлов (максимум %d)", maxMediaPerPub))
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		id := strings.TrimSpace(item)
		if id == "" {
			continue
		}
		if err := validateUUID(id, "media_ids"); err != nil {
			return nil, err
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func normalizePagination(page, limit int) (int, int) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	return page, limit
}

func mapRepoErr(err error) error {
	switch {
	case errors.Is(err, repository.ErrNotFound):
		return apperr.NotFound(apperr.ReasonNotFound, "Публикация не найдена")
	case errors.Is(err, repository.ErrForbidden):
		return apperr.PermissionDenied(apperr.ReasonForbidden, "Недостаточно прав для изменения публикации")
	case errors.Is(err, repository.ErrDraftFavorite):
		return apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Черновик нельзя добавить в избранное")
	default:
		return apperr.Internal("Внутренняя ошибка сервера", err)
	}
}
