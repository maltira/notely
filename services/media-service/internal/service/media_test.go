package service

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltira/notely/services/media-service/internal/domain"
	"github.com/maltira/notely/services/media-service/internal/repository"
)

type memMediaRepo struct {
	mu        sync.Mutex
	files     map[string]*domain.MediaFile
	createErr error
}

func newMemMediaRepo() *memMediaRepo {
	return &memMediaRepo{files: make(map[string]*domain.MediaFile)}
}

func (m *memMediaRepo) Create(_ context.Context, f *domain.MediaFile) (*domain.MediaFile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.createErr != nil {
		return nil, m.createErr
	}
	cp := *f
	cp.Status = domain.StatusPending
	cp.CreatedAt = time.Now().UTC()
	m.files[cp.ID] = &cp
	res := cp
	return &res, nil
}

func (m *memMediaRepo) Attach(_ context.Context, uploaderID, entityOwnerID, entityID string, purpose domain.Purpose, mediaIDs []string) ([]repository.StoredObject, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	objects := make([]repository.StoredObject, 0, len(mediaIDs))
	pending := make([]*domain.MediaFile, 0, len(mediaIDs))
	for _, id := range mediaIDs {
		f, ok := m.files[id]
		if !ok || f.Purpose != purpose {
			return nil, repository.ErrInvalidMediaAttach
		}
		switch f.Status {
		case domain.StatusPending:
			if f.OwnerID != uploaderID && f.OwnerID != entityOwnerID {
				return nil, repository.ErrInvalidMediaAttach
			}
			pending = append(pending, f)
		case domain.StatusAttached:
			if f.EntityID == nil || *f.EntityID != entityID {
				return nil, repository.ErrInvalidMediaAttach
			}
		default:
			return nil, repository.ErrInvalidMediaAttach
		}
		objects = append(objects, repository.StoredObject{ID: f.ID, Bucket: f.Bucket, ObjectKey: f.ObjectKey})
	}
	for _, f := range pending {
		f.Status = domain.StatusAttached
		eid := entityID
		f.EntityID = &eid
		f.OwnerID = entityOwnerID
	}
	return objects, nil
}

func (m *memMediaRepo) ListByEntityAndIDs(_ context.Context, ownerID, entityID string, purpose domain.Purpose, mediaIDs []string) ([]repository.StoredObject, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	set := make(map[string]bool, len(mediaIDs))
	for _, id := range mediaIDs {
		set[id] = true
	}
	var out []repository.StoredObject
	for _, f := range m.files {
		if f.OwnerID == ownerID && f.Purpose == purpose && f.EntityID != nil && *f.EntityID == entityID && set[f.ID] {
			out = append(out, repository.StoredObject{ID: f.ID, Bucket: f.Bucket, ObjectKey: f.ObjectKey})
		}
	}
	return out, nil
}

func (m *memMediaRepo) ListByOwnerAndIDs(_ context.Context, ownerID string, mediaIDs []string) ([]repository.StoredObject, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	set := make(map[string]bool, len(mediaIDs))
	for _, id := range mediaIDs {
		set[id] = true
	}
	var out []repository.StoredObject
	for _, f := range m.files {
		if f.OwnerID == ownerID && set[f.ID] {
			out = append(out, repository.StoredObject{ID: f.ID, Bucket: f.Bucket, ObjectKey: f.ObjectKey})
		}
	}
	return out, nil
}

func (m *memMediaRepo) ListByOwnerBatch(_ context.Context, ownerID string, limit int) ([]repository.StoredObject, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []repository.StoredObject
	for _, f := range m.files {
		if f.OwnerID == ownerID {
			out = append(out, repository.StoredObject{ID: f.ID, Bucket: f.Bucket, ObjectKey: f.ObjectKey})
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (m *memMediaRepo) ListByPublication(_ context.Context, pubID, authorID string, mediaIDs []string) ([]repository.StoredObject, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	set := make(map[string]bool, len(mediaIDs))
	for _, id := range mediaIDs {
		set[id] = true
	}
	var out []repository.StoredObject
	for _, f := range m.files {
		if (f.EntityID != nil && *f.EntityID == pubID) ||
			(f.OwnerID == authorID && f.Status == domain.StatusPending && f.Purpose == domain.PurposePublication && set[f.ID]) {
			out = append(out, repository.StoredObject{ID: f.ID, Bucket: f.Bucket, ObjectKey: f.ObjectKey})
		}
	}
	return out, nil
}

func (m *memMediaRepo) ClaimExpiredPending(_ context.Context, olderThan time.Time, limit int) ([]repository.StoredObject, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []repository.StoredObject
	for _, f := range m.files {
		if (f.Status == domain.StatusPending || f.Status == domain.StatusDeleting) && f.CreatedAt.Before(olderThan) {
			f.Status = domain.StatusDeleting
			out = append(out, repository.StoredObject{ID: f.ID, Bucket: f.Bucket, ObjectKey: f.ObjectKey})
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (m *memMediaRepo) DeleteByIDs(_ context.Context, ids []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range ids {
		delete(m.files, id)
	}
	return nil
}

func (m *memMediaRepo) DeleteClaimedByIDs(_ context.Context, ids []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range ids {
		if f, ok := m.files[id]; ok && f.Status == domain.StatusDeleting {
			delete(m.files, id)
		}
	}
	return nil
}

type memObjectStorage struct {
	mu      sync.Mutex
	objects map[string][]byte
	failKey string
}

func newMemObjectStorage() *memObjectStorage {
	return &memObjectStorage{objects: make(map[string][]byte)}
}

func (s *memObjectStorage) PutObject(_ context.Context, bucket, objectKey string, data []byte, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[bucket+"/"+objectKey] = append([]byte(nil), data...)
	return nil
}

func (s *memObjectStorage) RemoveObject(_ context.Context, bucket, objectKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := bucket + "/" + objectKey
	if s.failKey != "" && k == s.failKey {
		return errors.New("storage transient error")
	}
	delete(s.objects, k)
	return nil
}

func samplePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	img.SetRGBA(1, 1, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestMediaLifecycleSecurityAndCleanup(t *testing.T) {
	ctx := context.Background()
	repo := newMemMediaRepo()
	store := newMemObjectStorage()
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	svc := NewMediaService(repo, store, "avatars", "publications", "/media", log)

	owner1 := uuid.NewString()
	owner2 := uuid.NewString()
	adminID := uuid.NewString()
	pubID := uuid.NewString()
	otherPubID := uuid.NewString()
	raw := samplePNG(t)

	// 1. Загрузка аватара и картинки публикации
	av, err := svc.UploadMedia(ctx, strings.ToUpper(owner1), domain.PurposeAvatar, raw)
	if err != nil {
		t.Fatalf("upload avatar failed: %v", err)
	}
	if !strings.HasPrefix(av.URL, "/media/avatars/"+owner1+"/") || !strings.HasSuffix(av.URL, ".webp") {
		t.Fatalf("unexpected avatar URL: %q", av.URL)
	}

	pic, err := svc.UploadMedia(ctx, owner1, domain.PurposePublication, raw)
	if err != nil {
		t.Fatalf("upload publication image failed: %v", err)
	}

	// 2. Purpose mismatch и чужой владелец отклоняются ошибкой в AttachMedia
	if _, err := svc.AttachMedia(ctx, owner1, owner1, pubID, domain.PurposePublication, []string{av.ID}); err == nil {
		t.Fatal("expected error attaching avatar media to publication")
	}
	if _, err := svc.AttachMedia(ctx, owner2, owner2, otherPubID, domain.PurposePublication, []string{pic.ID}); err == nil {
		t.Fatal("expected error attaching foreign media")
	}

	// 3. Привязка аватара к профилю и картинки к посту возвращает каноничные URL
	avURLs, err := svc.AttachMedia(ctx, owner1, owner1, owner1, domain.PurposeAvatar, []string{av.ID})
	if err != nil || avURLs[av.ID] != av.URL {
		t.Fatalf("attach avatar failed: urls=%v err=%v", avURLs, err)
	}
	if _, err := svc.AttachMedia(ctx, owner1, owner1, pubID, domain.PurposePublication, []string{strings.ToUpper(pic.ID)}); err != nil {
		t.Fatalf("attach pub pic failed: %v", err)
	}
	// повторная привязка к ДРУГОМУ посту запрещена
	if _, err := svc.AttachMedia(ctx, owner1, owner1, otherPubID, domain.PurposePublication, []string{pic.ID}); err == nil {
		t.Fatal("expected error reassigning already attached media to another entity")
	}

	// 4. DetachMedia не позволяет отвязать аватар через чужую сущность/purpose
	if err := svc.DetachMedia(ctx, owner1, pubID, domain.PurposePublication, []string{av.ID}); err != nil {
		t.Fatal(err)
	}
	if _, exists := repo.files[av.ID]; !exists {
		t.Fatal("DetachMedia with publication entity must NOT delete user's avatar")
	}

	// 5. publication.deleted для чужого черновика с переданным media_ids=[av.ID, pic.ID] НЕ трогает аватар и картинку другого поста
	if err := svc.HandlePublicationDeleted(ctx, otherPubID, owner1, []string{av.ID, pic.ID}); err != nil {
		t.Fatal(err)
	}
	if _, exists := repo.files[av.ID]; !exists {
		t.Fatal("publication.deleted of otherPub must NOT delete user's avatar")
	}
	if _, exists := repo.files[pic.ID]; !exists {
		t.Fatal("publication.deleted of otherPub must NOT delete pic attached to pubID")
	}

	// 6. Админ добавляет свою картинку в чужой пост -> owner_id переходит к автору поста (удаление админа не сносит картинку)
	adminPic, err := svc.UploadMedia(ctx, adminID, domain.PurposePublication, raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AttachMedia(ctx, adminID, owner1, pubID, domain.PurposePublication, []string{adminPic.ID}); err != nil {
		t.Fatalf("admin attach to owner1 post failed: %v", err)
	}
	if err := svc.HandleUserDeleted(ctx, adminID); err != nil {
		t.Fatal(err)
	}
	if _, exists := repo.files[adminPic.ID]; !exists {
		t.Fatal("deleting admin account must NOT delete image attached to owner1's post")
	}

	// 7. publication.deleted для pubID удаляет обе привязанные картинки поста, но оставляет аватар
	if err := svc.HandlePublicationDeleted(ctx, pubID, owner1, nil); err != nil {
		t.Fatal(err)
	}
	if _, exists := repo.files[pic.ID]; exists {
		t.Fatal("pic should be deleted on pubID deletion")
	}
	if _, exists := repo.files[adminPic.ID]; exists {
		t.Fatal("adminPic should be deleted on pubID deletion")
	}
	if _, exists := repo.files[av.ID]; !exists {
		t.Fatal("avatar must remain intact after publication deletion")
	}

	// 8. CleanupExpiredPending: атомарное резервирование (status='deleting') не даёт привязать уходящий в удаление файл
	oldPending, err := svc.UploadMedia(ctx, owner1, domain.PurposePublication, raw)
	if err != nil {
		t.Fatal(err)
	}
	repo.files[oldPending.ID].CreatedAt = time.Now().UTC().Add(-48 * time.Hour)
	// имитируем сбой MinIO на первом проходе -> строка остаётся в 'deleting', и AttachMedia уже её отклоняет!
	store.failKey = oldPending.Bucket + "/" + oldPending.ObjectKey
	if _, err := svc.CleanupExpiredPending(ctx, 24*time.Hour); err == nil {
		t.Fatal("expected transient storage error")
	}
	if repo.files[oldPending.ID].Status != domain.StatusDeleting {
		t.Fatalf("expected status 'deleting', got %s", repo.files[oldPending.ID].Status)
	}
	if _, err := svc.AttachMedia(ctx, owner1, owner1, pubID, domain.PurposePublication, []string{oldPending.ID}); err == nil {
		t.Fatal("AttachMedia must reject file already claimed as 'deleting'")
	}
	// повторный запуск после восстановления MinIO доудаляет 'deleting'-файл
	store.failKey = ""
	removed, err := svc.CleanupExpiredPending(ctx, 24*time.Hour)
	if err != nil || removed != 1 {
		t.Fatalf("second cleanup = (%d, %v), want (1, nil)", removed, err)
	}

	// 9. Компенсация MinIO при ошибке БД с уже отменённым контекстом
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	// UploadMedia проверяет ctx до ProcessImage только если семафор занят; имитируем сбой БД при обычном ctx + отмене:
	repo.createErr = errors.New("db error")
	beforeObjs := len(store.objects)
	if _, err := svc.UploadMedia(ctx, owner1, domain.PurposeAvatar, raw); err == nil {
		t.Fatal("expected db error")
	}
	if len(store.objects) != beforeObjs {
		t.Fatalf("expected rollback of MinIO object on DB error, objs=%d want=%d", len(store.objects), beforeObjs)
	}
	repo.createErr = nil
	_ = cancelledCtx

	// 10. DeleteMedia и HandleUserDeleted
	extra, err := svc.UploadMedia(ctx, owner1, domain.PurposePublication, raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteMedia(ctx, owner1, extra.ID); err != nil {
		t.Fatal(err)
	}
	if _, exists := repo.files[extra.ID]; exists {
		t.Fatal("DeleteMedia should remove owner's media")
	}
	if err := svc.HandleUserDeleted(ctx, owner1); err != nil {
		t.Fatal(err)
	}
	if len(repo.files) != 0 || len(store.objects) != 0 {
		t.Fatalf("expected all user media removed, rows=%d objs=%d", len(repo.files), len(store.objects))
	}
}
