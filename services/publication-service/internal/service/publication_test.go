package service

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltira/notely/pkg/apperr"
	"github.com/maltira/notely/services/publication-service/internal/domain"
	"github.com/maltira/notely/services/publication-service/internal/repository"
)

type memPubRepo struct {
	pubs map[string]*domain.Publication
	favs map[string]bool
}

func newMemPubRepo() *memPubRepo {
	return &memPubRepo{
		pubs: make(map[string]*domain.Publication),
		favs: make(map[string]bool),
	}
}

func (m *memPubRepo) CreatePublication(_ context.Context, p *domain.Publication, cats []string) (*domain.Publication, error) {
	cp := *p
	cp.ID = uuid.NewString()
	cp.CreatedAt = time.Now().UTC()
	cp.UpdatedAt = cp.CreatedAt
	for i, c := range cats {
		cp.Categories = append(cp.Categories, domain.PublicationCategory{
			CategoryID:   uuid.NewString(),
			Name:         c,
			DisplayOrder: int32(i),
		})
	}
	m.pubs[cp.ID] = &cp
	res := cp
	return &res, nil
}

func (m *memPubRepo) UpdatePublication(_ context.Context, id, actorID string, isAdmin bool, patch domain.UpdatePatch) (*repository.UpdateResult, error) {
	p, ok := m.pubs[id]
	if !ok {
		return nil, repository.ErrNotFound
	}
	if p.UserID != actorID && !isAdmin {
		if p.IsDraft {
			return nil, repository.ErrNotFound
		}
		return nil, repository.ErrForbidden
	}
	wasDraft := p.IsDraft
	next := *p
	if patch.Title != nil {
		next.Title = *patch.Title
	}
	if patch.ContentJSON != nil {
		next.ContentJSON = patch.ContentJSON
	}
	if patch.PlainText != nil {
		next.PlainText = *patch.PlainText
	}
	if patch.IsDraft != nil {
		next.IsDraft = *patch.IsDraft
	}
	var detached []string
	if patch.ReplaceMedia {
		keep := make(map[string]bool)
		for _, mid := range patch.MediaIDs {
			keep[mid] = true
		}
		for _, old := range p.MediaIDs {
			if !keep[old] {
				detached = append(detached, old)
			}
		}
		next.MediaIDs = patch.MediaIDs
	}
	if patch.Validate != nil {
		if err := patch.Validate(wasDraft, next); err != nil {
			return nil, err
		}
	}
	*p = next
	if patch.ReplaceCategories {
		p.Categories = nil
		for i, c := range patch.Categories {
			p.Categories = append(p.Categories, domain.PublicationCategory{CategoryID: uuid.NewString(), Name: c, DisplayOrder: int32(i)})
		}
	}
	p.UpdatedAt = time.Now().UTC()
	cp := *p
	return &repository.UpdateResult{
		Publication:      &cp,
		PublishedNow:     wasDraft && !cp.IsDraft,
		DetachedMediaIDs: detached,
	}, nil
}

func (m *memPubRepo) DeletePublication(_ context.Context, id, actorID string, isAdmin bool) (*repository.DeletedPublication, error) {
	p, ok := m.pubs[id]
	if !ok {
		return nil, repository.ErrNotFound
	}
	if p.UserID != actorID && !isAdmin {
		if p.IsDraft {
			return nil, repository.ErrNotFound
		}
		return nil, repository.ErrForbidden
	}
	delete(m.pubs, id)
	return &repository.DeletedPublication{ID: id, AuthorID: p.UserID, MediaIDs: p.MediaIDs}, nil
}

func (m *memPubRepo) GetPublicationByID(_ context.Context, id string) (*domain.Publication, error) {
	p, ok := m.pubs[id]
	if !ok {
		return nil, repository.ErrNotFound
	}
	cp := *p
	return &cp, nil
}

func (m *memPubRepo) ListPublications(_ context.Context, _ domain.ListFilter) ([]domain.Publication, int64, error) {
	var out []domain.Publication
	for _, p := range m.pubs {
		if !p.IsDraft {
			out = append(out, *p)
		}
	}
	return out, int64(len(out)), nil
}

func (m *memPubRepo) ListPublicationsByAuthors(_ context.Context, authorIDs []string, _, _ int, _ string) ([]domain.Publication, int64, error) {
	set := make(map[string]bool)
	for _, id := range authorIDs {
		set[id] = true
	}
	var out []domain.Publication
	for _, p := range m.pubs {
		if !p.IsDraft && set[p.UserID] {
			out = append(out, *p)
		}
	}
	return out, int64(len(out)), nil
}

func (m *memPubRepo) ListPublicationsByUser(_ context.Context, userID string, isDraft bool, _, _ int, _ string) ([]domain.Publication, int64, error) {
	var out []domain.Publication
	for _, p := range m.pubs {
		if p.UserID == userID && p.IsDraft == isDraft {
			out = append(out, *p)
		}
	}
	return out, int64(len(out)), nil
}

func (m *memPubRepo) ListCategories(_ context.Context, _ string) ([]domain.Category, error) {
	counts := make(map[string]int64)
	names := make(map[string]string)
	for _, p := range m.pubs {
		if p.IsDraft {
			continue
		}
		for _, c := range p.Categories {
			k := strings.ToLower(c.Name)
			counts[k]++
			names[k] = c.Name
		}
	}
	var out []domain.Category
	for k, cnt := range counts {
		out = append(out, domain.Category{ID: uuid.NewString(), Name: names[k], PublicationsCount: cnt})
	}
	return out, nil
}

func (m *memPubRepo) SetFavorite(_ context.Context, userID, pubID string, isFavorite bool) (*repository.FavoriteResult, error) {
	p, ok := m.pubs[pubID]
	if !ok {
		return nil, repository.ErrNotFound
	}
	if p.IsDraft {
		if p.UserID != userID {
			return nil, repository.ErrNotFound
		}
		return nil, repository.ErrDraftFavorite
	}
	k := userID + ":" + pubID
	changed := false
	if isFavorite && !m.favs[k] {
		m.favs[k] = true
		p.FavoritesCount++
		changed = true
	} else if !isFavorite && m.favs[k] {
		delete(m.favs, k)
		p.FavoritesCount--
		changed = true
	}
	return &repository.FavoriteResult{
		IsFavorite:     isFavorite,
		FavoritesCount: p.FavoritesCount,
		Changed:        changed,
		AuthorID:       p.UserID,
		Title:          p.Title,
	}, nil
}

func (m *memPubRepo) CheckFavoritesBatch(_ context.Context, userID string, pubIDs []string) (map[string]bool, error) {
	out := make(map[string]bool, len(pubIDs))
	for _, id := range pubIDs {
		out[id] = m.favs[userID+":"+id]
	}
	return out, nil
}

func (m *memPubRepo) ListFavorites(_ context.Context, userID string, _, _ int, _ string) ([]domain.Publication, int64, error) {
	var out []domain.Publication
	for _, p := range m.pubs {
		if !p.IsDraft && m.favs[userID+":"+p.ID] {
			out = append(out, *p)
		}
	}
	return out, int64(len(out)), nil
}

func (m *memPubRepo) DeleteByUserID(_ context.Context, userID string) ([]repository.DeletedPublication, error) {
	var del []repository.DeletedPublication
	for id, p := range m.pubs {
		if p.UserID == userID {
			del = append(del, repository.DeletedPublication{ID: id, AuthorID: p.UserID, MediaIDs: p.MediaIDs})
			delete(m.pubs, id)
		}
	}
	return del, nil
}

type fakePubEvents struct {
	topics []string
}

func (f *fakePubEvents) Publish(_ context.Context, topic, _ string, _ any) error {
	f.topics = append(f.topics, topic)
	return nil
}

func TestPublicationLifecycleDraftAutosaveAndFavorites(t *testing.T) {
	ctx := context.Background()
	repo := newMemPubRepo()
	pubEv := &fakePubEvents{}
	svc := NewPublicationService(repo, pubEv, slog.New(slog.NewJSONHandler(io.Discard, nil)))

	author := uuid.NewString()
	reader := uuid.NewString()
	media1 := uuid.NewString()
	media2 := uuid.NewString()
	doc := []byte(`{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"Текст заметки"}]}]}`)

	// 1. Больше 4 категорий -> 400 TOO_MANY_CATEGORIES
	if _, err := svc.CreatePublication(ctx, CreateInput{
		UserID:      author,
		Title:       "Заголовок",
		ContentJSON: doc,
		Categories:  []string{"Go", "Rust", "SQL", "Linux", "Docker"},
	}); err == nil {
		t.Fatal("expected error for >4 categories")
	} else if appErr := apperr.FromGRPC(apperr.ToGRPC(err)); appErr.Reason != apperr.ReasonTooManyCategories {
		t.Fatalf("expected reason %s, got %s", apperr.ReasonTooManyCategories, appErr.Reason)
	}

	// 2. Создание черновика не публикует событие и скрыто от чужих читателей
	draft, err := svc.CreatePublication(ctx, CreateInput{
		UserID:      author,
		Title:       "Черновик",
		ContentJSON: doc,
		IsDraft:     true,
		Categories:  []string{"Go", "go", "Backend"},
		MediaIDs:    []string{media1},
	})
	if err != nil {
		t.Fatalf("CreatePublication draft failed: %v", err)
	}
	if len(draft.Categories) != 2 {
		t.Fatalf("expected deduplicated 2 categories, got %d", len(draft.Categories))
	}
	if len(pubEv.topics) != 0 {
		t.Fatalf("expected 0 kafka events for draft, got %v", pubEv.topics)
	}
	if _, err := svc.GetPublication(ctx, draft.ID, &reader, false); err == nil {
		t.Fatal("expected draft to be hidden from non-owner")
	}
	if _, _, err := svc.SetFavorite(ctx, reader, draft.ID, true); err == nil {
		t.Fatal("expected error favoriting draft")
	}

	// 3. Автосохранение черновика не публикует пост даже если передан is_draft=false
	notDraft := false
	newTitle := "Готовая статья"
	updated, detached, err := svc.UpdatePublication(ctx, UpdateInput{
		ID:           draft.ID,
		ActorID:      author,
		Title:        &newTitle,
		IsDraft:      &notDraft,
		ReplaceMedia: true,
		MediaIDs:     []string{media2},
		IsAutosave:   true,
	})
	if err != nil {
		t.Fatalf("autosave failed: %v", err)
	}
	if !updated.IsDraft || len(pubEv.topics) != 0 {
		t.Fatalf("autosave must not publish draft: isDraft=%v events=%v", updated.IsDraft, pubEv.topics)
	}
	if len(detached) != 1 || detached[0] != media1 {
		t.Fatalf("expected detached media %s, got %v", media1, detached)
	}

	// 4. Публикация черновика (is_draft: true -> false) публикует publication.published
	published, _, err := svc.UpdatePublication(ctx, UpdateInput{
		ID:      draft.ID,
		ActorID: author,
		IsDraft: &notDraft,
	})
	if err != nil || published.IsDraft {
		t.Fatalf("publish draft failed: err=%v pub=%+v", err, published)
	}
	if len(pubEv.topics) != 1 || pubEv.topics[0] != "publication.published" {
		t.Fatalf("expected publication.published event, got %v", pubEv.topics)
	}

	// 5. Избранное: автор не шлёт уведомление себе; читатель шлёт ровно 1 раз
	if _, cnt, err := svc.SetFavorite(ctx, author, published.ID, true); err != nil || cnt != 1 {
		t.Fatalf("author favorite failed: cnt=%d err=%v", cnt, err)
	}
	if len(pubEv.topics) != 1 {
		t.Fatalf("expected no publication.favorited for self-favorite, got %v", pubEv.topics)
	}
	if _, cnt, err := svc.SetFavorite(ctx, reader, published.ID, true); err != nil || cnt != 2 {
		t.Fatalf("reader favorite failed: cnt=%d err=%v", cnt, err)
	}
	if _, cnt, err := svc.SetFavorite(ctx, reader, published.ID, true); err != nil || cnt != 2 {
		t.Fatalf("duplicate reader favorite failed: cnt=%d err=%v", cnt, err)
	}
	if len(pubEv.topics) != 2 || pubEv.topics[1] != "publication.favorited" {
		t.Fatalf("expected single publication.favorited event, got %v", pubEv.topics)
	}

	// 6. Чужой пользователь не может удалить, админ может
	if err := svc.DeletePublication(ctx, published.ID, reader, false); err == nil {
		t.Fatal("expected 403 for non-owner delete")
	} else if apperr.FromGRPC(apperr.ToGRPC(err)).HTTPStatus != 403 {
		t.Fatalf("expected 403, got %d", apperr.FromGRPC(apperr.ToGRPC(err)).HTTPStatus)
	}
	if err := svc.DeletePublication(ctx, published.ID, reader, true); err != nil {
		t.Fatalf("admin delete failed: %v", err)
	}
	if len(pubEv.topics) != 3 || pubEv.topics[2] != "publication.deleted" {
		t.Fatalf("expected publication.deleted event, got %v", pubEv.topics)
	}
}

func TestPublicationEdgeCasesAndInvariants(t *testing.T) {
	ctx := context.Background()
	repo := newMemPubRepo()
	pubEv := &fakePubEvents{}
	svc := NewPublicationService(repo, pubEv, slog.New(slog.NewJSONHandler(io.Discard, nil)))

	author := uuid.NewString()
	reader := uuid.NewString()
	media1 := uuid.NewString()
	doc := []byte(`{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"Текст"}]}]}`)
	emptyDoc := []byte(`{"type":"doc","content":[]}`)

	// 1. media_ids с одними пробелами не должны проходить проверку пустой публикации
	if _, err := svc.CreatePublication(ctx, CreateInput{
		UserID:      author,
		Title:       "Пустой пост",
		ContentJSON: emptyDoc,
		MediaIDs:    []string{"   "},
	}); err == nil {
		t.Fatal("expected error when plain_text is empty and media_ids only has spaces")
	}

	// 2. Пустой черновик можно создать и очищать ему заголовок без is_autosave, но нельзя опубликовать
	emptyDraft, err := svc.CreatePublication(ctx, CreateInput{
		UserID:      author,
		Title:       "Набросок",
		ContentJSON: emptyDoc,
		IsDraft:     true,
	})
	if err != nil {
		t.Fatalf("create empty draft failed: %v", err)
	}
	emptyTitle := ""
	if _, _, err := svc.UpdatePublication(ctx, UpdateInput{
		ID:      emptyDraft.ID,
		ActorID: author,
		Title:   &emptyTitle,
	}); err != nil {
		t.Fatalf("expected clearing title on draft to succeed, got: %v", err)
	}
	notDraft := false
	if _, _, err := svc.UpdatePublication(ctx, UpdateInput{
		ID:      emptyDraft.ID,
		ActorID: author,
		IsDraft: &notDraft,
	}); err == nil {
		t.Fatal("expected publishing empty draft to fail with 400")
	}

	// 3. Чужой черновик отдаёт 404 (а не 403/400) на PATCH, DELETE, favorite
	if _, _, err := svc.UpdatePublication(ctx, UpdateInput{ID: emptyDraft.ID, ActorID: reader, Title: &emptyTitle}); apperr.FromGRPC(apperr.ToGRPC(err)).HTTPStatus != 404 {
		t.Fatalf("expected 404 on non-owner draft PATCH, got %v", err)
	}
	if err := svc.DeletePublication(ctx, emptyDraft.ID, reader, false); apperr.FromGRPC(apperr.ToGRPC(err)).HTTPStatus != 404 {
		t.Fatalf("expected 404 on non-owner draft DELETE, got %v", err)
	}
	if _, _, err := svc.SetFavorite(ctx, reader, emptyDraft.ID, true); apperr.FromGRPC(apperr.ToGRPC(err)).HTTPStatus != 404 {
		t.Fatalf("expected 404 on non-owner draft favorite, got %v", err)
	}

	// 4. Опубликованный пост нельзя вернуть в черновик (is_draft: false -> true) и нельзя затереть заголовок через is_autosave
	pub, err := svc.CreatePublication(ctx, CreateInput{
		UserID:      author,
		Title:       "Опубликовано",
		ContentJSON: doc,
		MediaIDs:    []string{media1},
	})
	if err != nil {
		t.Fatalf("create published failed: %v", err)
	}
	asDraft := true
	if _, _, err := svc.UpdatePublication(ctx, UpdateInput{
		ID:      pub.ID,
		ActorID: author,
		IsDraft: &asDraft,
	}); err == nil {
		t.Fatal("expected unpublishing published post to fail with 400")
	}
	if _, _, err := svc.UpdatePublication(ctx, UpdateInput{
		ID:         pub.ID,
		ActorID:    author,
		Title:      &emptyTitle,
		IsAutosave: true,
	}); err == nil {
		t.Fatal("expected clearing title on published post via autosave to fail")
	}

	// 5. UUID в верхнем регистре в media_ids канонизируется и не даёт ложных detached_media_ids
	_, detached, err := svc.UpdatePublication(ctx, UpdateInput{
		ID:           pub.ID,
		ActorID:      author,
		ReplaceMedia: true,
		MediaIDs:     []string{strings.ToUpper(media1)},
	})
	if err != nil {
		t.Fatalf("update with uppercase media uuid failed: %v", err)
	}
	if len(detached) != 0 {
		t.Fatalf("expected 0 detached media for same UUID in uppercase, got %v", detached)
	}

	// 6. HandleUserDeleted публикует publication.deleted даже для постов без media_ids
	pubEv.topics = nil
	if err := svc.HandleUserDeleted(ctx, strings.ToUpper(author)); err != nil {
		t.Fatalf("HandleUserDeleted failed: %v", err)
	}
	if len(pubEv.topics) != 2 {
		t.Fatalf("expected 2 publication.deleted events (for both draft without media and published), got %v", pubEv.topics)
	}

	// 7. Сортировка букв категорий: «Ё» между «Е» и «Ж», «#» в конце
	groups := groupCategoriesByLetter([]domain.Category{
		{Name: "123"},
		{Name: "Ёлка"},
		{Name: "Жизнь"},
		{Name: "Еда"},
		{Name: "Архитектура"},
		{Name: "Go"},
	})
	gotLetters := make([]string, 0, len(groups))
	for _, g := range groups {
		gotLetters = append(gotLetters, g.Letter)
	}
	want := "G,А,Е,Ё,Ж,#"
	if strings.Join(gotLetters, ",") != want {
		t.Fatalf("letters order = %q, want %q", strings.Join(gotLetters, ","), want)
	}
}
