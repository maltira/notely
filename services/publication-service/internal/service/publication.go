package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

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
	userID, err := parseUUID(in.UserID, "user_id")
	if err != nil {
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

	cats, err := normalizeCategories(in.Categories)
	if err != nil {
		return nil, err
	}
	mediaIDs, err := normalizeMediaIDs(in.MediaIDs)
	if err != nil {
		return nil, err
	}
	if !in.IsDraft && plainText == "" && len(mediaIDs) == 0 {
		return nil, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Публикация не может быть пустой")
	}

	created, err := s.repo.CreatePublication(ctx, &domain.Publication{
		UserID:      userID,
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
	id, err := parseUUID(in.ID, "id")
	if err != nil {
		return nil, nil, err
	}
	actorID, err := parseUUID(in.ActorID, "actor_id")
	if err != nil {
		return nil, nil, err
	}

	var patch domain.UpdatePatch
	if in.Title != nil {
		t := strings.TrimSpace(*in.Title)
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
	// автосохранение не может случайно опубликовать черновик или изменить статус публикации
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

	// проверяем бизнес-инварианты на итоговом состоянии под строчной блокировкой FOR UPDATE
	patch.Validate = func(wasDraft bool, next domain.Publication) error {
		if !wasDraft && next.IsDraft {
			return apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Опубликованную публикацию нельзя вернуть в черновик")
		}
		if err := validateTitle(next.Title, next.IsDraft); err != nil {
			return err
		}
		if !next.IsDraft && next.PlainText == "" && len(next.MediaIDs) == 0 {
			return apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Публикация не может быть пустой")
		}
		return nil
	}

	res, err := s.repo.UpdatePublication(ctx, id, actorID, in.IsAdmin, patch)
	if err != nil {
		return nil, nil, mapRepoErr(err)
	}

	if res.PublishedNow && !in.IsAutosave {
		s.publishPublished(ctx, res.Publication)
	}
	return res.Publication, res.DetachedMediaIDs, nil
}

func (s *PublicationService) DeletePublication(ctx context.Context, id, actorID string, isAdmin bool) error {
	pubID, err := parseUUID(id, "id")
	if err != nil {
		return err
	}
	actor, err := parseUUID(actorID, "actor_id")
	if err != nil {
		return err
	}
	deleted, err := s.repo.DeletePublication(ctx, pubID, actor, isAdmin)
	if err != nil {
		return mapRepoErr(err)
	}
	s.publishDeleted(ctx, deleted)
	return nil
}

func (s *PublicationService) GetPublication(ctx context.Context, id string, viewerID *string, isAdmin bool) (*domain.Publication, error) {
	pubID, err := parseUUID(id, "id")
	if err != nil {
		return nil, err
	}
	var canonicalViewer string
	if viewerID != nil && *viewerID != "" {
		if u, err := uuid.Parse(*viewerID); err == nil {
			canonicalViewer = u.String()
		}
	}

	pub, err := s.repo.GetPublicationByID(ctx, pubID)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if pub.IsDraft {
		isOwner := canonicalViewer != "" && canonicalViewer == pub.UserID
		if !isOwner && !isAdmin {
			return nil, apperr.NotFound(apperr.ReasonNotFound, "Публикация не найдена")
		}
	}
	return pub, nil
}

func (s *PublicationService) ListPublications(ctx context.Context, f domain.ListFilter) ([]domain.Publication, int64, error) {
	f.Page, f.Limit = normalizePagination(f.Page, f.Limit)
	if f.CategoryID != "" {
		catID, err := parseUUID(f.CategoryID, "category_id")
		if err != nil {
			return nil, 0, err
		}
		f.CategoryID = catID
	}
	pubs, total, err := s.repo.ListPublications(ctx, f)
	if err != nil {
		return nil, 0, apperr.Internal("Не удалось получить ленту публикаций", err)
	}
	return pubs, total, nil
}

func (s *PublicationService) ListPublicationsByAuthors(ctx context.Context, authorIDs []string, page, limit int, search string) ([]domain.Publication, int64, error) {
	page, limit = normalizePagination(page, limit)
	seen := make(map[string]struct{}, len(authorIDs))
	valid := make([]string, 0, len(authorIDs))
	for _, rawID := range authorIDs {
		if u, err := uuid.Parse(rawID); err == nil {
			canonical := u.String()
			if _, dup := seen[canonical]; !dup {
				seen[canonical] = struct{}{}
				valid = append(valid, canonical)
			}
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
	uid, err := parseUUID(userID, "user_id")
	if err != nil {
		return nil, 0, err
	}
	page, limit = normalizePagination(page, limit)
	pubs, total, err := s.repo.ListPublicationsByUser(ctx, uid, isDraft, page, limit, search)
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
	uid, err := parseUUID(userID, "user_id")
	if err != nil {
		return false, 0, err
	}
	pid, err := parseUUID(pubID, "publication_id")
	if err != nil {
		return false, 0, err
	}
	res, err := s.repo.SetFavorite(ctx, uid, pid, isFavorite)
	if err != nil {
		return false, 0, mapRepoErr(err)
	}

	// TODO(tech-debt): перенести публикацию событий Kafka на transactional outbox
	if res.Changed && res.IsFavorite && res.AuthorID != uid && s.publisher != nil {
		env := kafka.NewEnvelope(
			kafka.TopicPublicationFavorited,
			logger.RequestIDFromContext(ctx),
			kafka.PublicationFavoritedPayload{
				PublicationID: pid,
				AuthorID:      res.AuthorID,
				ActorID:       uid,
				Title:         res.Title,
			},
		)
		if err := s.publisher.Publish(ctx, kafka.TopicPublicationFavorited, res.AuthorID, env); err != nil {
			logger.FromContext(ctx, s.log).Error("failed to publish publication.favorited event",
				slog.String("publication_id", pid),
				slog.String("error", err.Error()),
			)
		}
	}
	return res.IsFavorite, res.FavoritesCount, nil
}

func (s *PublicationService) CheckFavoritesBatch(ctx context.Context, userID string, pubIDs []string) (map[string]bool, error) {
	uid, err := parseUUID(userID, "user_id")
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(pubIDs))
	valid := make([]string, 0, len(pubIDs))
	for _, rawID := range pubIDs {
		if u, err := uuid.Parse(rawID); err == nil {
			canonical := u.String()
			if _, dup := seen[canonical]; !dup {
				seen[canonical] = struct{}{}
				valid = append(valid, canonical)
			}
		}
	}
	res, err := s.repo.CheckFavoritesBatch(ctx, uid, valid)
	if err != nil {
		return nil, apperr.Internal("Не удалось проверить избранное", err)
	}
	return res, nil
}

func (s *PublicationService) ListFavorites(ctx context.Context, userID string, page, limit int, search string) ([]domain.Publication, int64, error) {
	uid, err := parseUUID(userID, "user_id")
	if err != nil {
		return nil, 0, err
	}
	page, limit = normalizePagination(page, limit)
	pubs, total, err := s.repo.ListFavorites(ctx, uid, page, limit, search)
	if err != nil {
		return nil, 0, apperr.Internal("Не удалось получить избранные публикации", err)
	}
	return pubs, total, nil
}

func (s *PublicationService) HandleUserDeleted(ctx context.Context, userID string) error {
	u, err := uuid.Parse(userID)
	if err != nil {
		return nil
	}
	deleted, err := s.repo.DeleteByUserID(ctx, u.String())
	if err != nil {
		return err
	}
	for i := range deleted {
		s.publishDeleted(ctx, &deleted[i])
	}
	return nil
}

func (s *PublicationService) publishPublished(ctx context.Context, pub *domain.Publication) {
	if s.publisher == nil {
		return
	}
	// TODO(tech-debt): перенести публикацию событий Kafka на transactional outbox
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
	// TODO(tech-debt): перенести публикацию событий Kafka на transactional outbox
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
	sort.Slice(letters, func(i, j int) bool {
		return letterLess(letters[i], letters[j])
	})
	groups := make([]domain.CategoryGroup, 0, len(letters))
	for _, l := range letters {
		groups = append(groups, domain.CategoryGroup{
			Letter:     l,
			Categories: byLetter[l],
		})
	}
	return groups
}

// letterLess упорядочивает буквы алфавита с учётом русской «Ё» после «Е» и помещает «#» в конец.
func letterLess(a, b string) bool {
	if a == b {
		return false
	}
	if a == "#" {
		return false
	}
	if b == "#" {
		return true
	}
	ra, _ := utf8.DecodeRuneInString(a)
	rb, _ := utf8.DecodeRuneInString(b)
	pa, sa := letterSortKey(ra)
	pb, sb := letterSortKey(rb)
	if pa != pb {
		return pa < pb
	}
	return sa < sb
}

func letterSortKey(r rune) (rune, int) {
	if r == 'Ё' {
		return 'Е', 1
	}
	return r, 0
}

func parseUUID(val, field string) (string, error) {
	u, err := uuid.Parse(val)
	if err != nil {
		return "", apperr.InvalidArgument(apperr.ReasonInvalidArgument, fmt.Sprintf("Некорректный UUID в поле %s", field))
	}
	return u.String(), nil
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
		return nil, apperr.InvalidArgument(apperr.ReasonTooManyCategories, fmt.Sprintf("Можно указать не более %d категорий", maxCategoriesPerPub))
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
		canonical, err := parseUUID(id, "media_ids")
		if err != nil {
			return nil, err
		}
		if _, dup := seen[canonical]; dup {
			continue
		}
		seen[canonical] = struct{}{}
		out = append(out, canonical)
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
	var appErr *apperr.Error
	if errors.As(err, &appErr) {
		return appErr
	}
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
