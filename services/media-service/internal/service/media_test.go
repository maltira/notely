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
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltira/notely/services/media-service/internal/domain"
	"github.com/maltira/notely/services/media-service/internal/repository"
)

type memMediaRepo struct {
	files     map[string]*domain.MediaFile
	createErr error
}

func newMemMediaRepo() *memMediaRepo {
	return &memMediaRepo{files: make(map[string]*domain.MediaFile)}
}

func (m *memMediaRepo) Create(_ context.Context, f *domain.MediaFile) (*domain.MediaFile, error) {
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

func (m *memMediaRepo) Attach(_ context.Context, ownerID, entityID string, mediaIDs []string) error {
	for _, id := range mediaIDs {
		f, ok := m.files[id]
		if !ok || f.OwnerID != ownerID {
			continue
		}
		if f.Status == domain.StatusPending || (f.EntityID != nil && *f.EntityID == entityID) {
			f.Status = domain.StatusAttached
			eid := entityID
			f.EntityID = &eid
		}
	}
	return nil
}

func (m *memMediaRepo) ListByOwnerAndIDs(_ context.Context, ownerID string, mediaIDs []string) ([]repository.StoredObject, error) {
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

func (m *memMediaRepo) ListByOwner(_ context.Context, ownerID string) ([]repository.StoredObject, error) {
	var out []repository.StoredObject
	for _, f := range m.files {
		if f.OwnerID == ownerID {
			out = append(out, repository.StoredObject{ID: f.ID, Bucket: f.Bucket, ObjectKey: f.ObjectKey})
		}
	}
	return out, nil
}

func (m *memMediaRepo) ListByPublication(_ context.Context, pubID, authorID string, mediaIDs []string) ([]repository.StoredObject, error) {
	set := make(map[string]bool, len(mediaIDs))
	for _, id := range mediaIDs {
		set[id] = true
	}
	var out []repository.StoredObject
	for _, f := range m.files {
		if (f.EntityID != nil && *f.EntityID == pubID) || (f.OwnerID == authorID && set[f.ID]) {
			out = append(out, repository.StoredObject{ID: f.ID, Bucket: f.Bucket, ObjectKey: f.ObjectKey})
		}
	}
	return out, nil
}

func (m *memMediaRepo) ListExpiredPending(_ context.Context, olderThan time.Time, limit int) ([]repository.StoredObject, error) {
	var out []repository.StoredObject
	for _, f := range m.files {
		if f.Status == domain.StatusPending && f.CreatedAt.Before(olderThan) {
			out = append(out, repository.StoredObject{ID: f.ID, Bucket: f.Bucket, ObjectKey: f.ObjectKey})
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (m *memMediaRepo) DeleteByIDs(_ context.Context, ids []string) error {
	for _, id := range ids {
		delete(m.files, id)
	}
	return nil
}

func (m *memMediaRepo) DeletePendingByIDs(_ context.Context, ids []string) error {
	for _, id := range ids {
		if f, ok := m.files[id]; ok && f.Status == domain.StatusPending {
			delete(m.files, id)
		}
	}
	return nil
}

type memObjectStorage struct {
	objects map[string][]byte
}

func newMemObjectStorage() *memObjectStorage {
	return &memObjectStorage{objects: make(map[string][]byte)}
}

func (s *memObjectStorage) PutObject(_ context.Context, bucket, objectKey string, data []byte, _ string) error {
	s.objects[bucket+"/"+objectKey] = append([]byte(nil), data...)
	return nil
}

func (s *memObjectStorage) RemoveObject(_ context.Context, bucket, objectKey string) error {
	delete(s.objects, bucket+"/"+objectKey)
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

func TestMediaLifecycleOwnershipAndCleanup(t *testing.T) {
	ctx := context.Background()
	repo := newMemMediaRepo()
	store := newMemObjectStorage()
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	svc := NewMediaService(repo, store, "avatars", "publications", "/media", log)

	owner1 := uuid.NewString()
	owner2 := uuid.NewString()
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
	if len(store.objects) != 2 {
		t.Fatalf("expected 2 stored objects, got %d", len(store.objects))
	}

	// 2. Чужой пользователь не может привязать или отвязать чужой файл (IDOR)
	if err := svc.AttachMedia(ctx, owner2, otherPubID, []string{pic.ID}); err != nil {
		t.Fatal(err)
	}
	if repo.files[pic.ID].Status != domain.StatusPending {
		t.Fatal("foreign user must not attach owner1 media")
	}
	if err := svc.DetachMedia(ctx, owner2, []string{pic.ID}); err != nil {
		t.Fatal(err)
	}
	if _, exists := repo.files[pic.ID]; !exists {
		t.Fatal("foreign user must not delete owner1 media")
	}

	// 3. Владелец привязывает картинку к посту; повторная привязка к другому посту игнорируется
	if err := svc.AttachMedia(ctx, owner1, pubID, []string{strings.ToUpper(pic.ID)}); err != nil {
		t.Fatal(err)
	}
	if repo.files[pic.ID].Status != domain.StatusAttached || *repo.files[pic.ID].EntityID != pubID {
		t.Fatalf("expected attached to %s, got %+v", pubID, repo.files[pic.ID])
	}
	if err := svc.AttachMedia(ctx, owner1, otherPubID, []string{pic.ID}); err != nil {
		t.Fatal(err)
	}
	if *repo.files[pic.ID].EntityID != pubID {
		t.Fatal("already attached media must not be reassigned to another entity")
	}

	// 4. Событие publication.deleted удаляет картинку поста из хранилища и БД, но не трогает аватар
	if err := svc.HandlePublicationDeleted(ctx, pubID, owner1, nil); err != nil {
		t.Fatal(err)
	}
	if _, exists := repo.files[pic.ID]; exists || len(store.objects) != 1 {
		t.Fatalf("expected publication image deleted, remaining objects=%d", len(store.objects))
	}

	// 5. Очистка просроченных pending-файлов удаляет только старый pending
	repo.files[av.ID].CreatedAt = time.Now().UTC().Add(-48 * time.Hour)
	fresh, err := svc.UploadMedia(ctx, owner1, domain.PurposePublication, raw)
	if err != nil {
		t.Fatal(err)
	}
	removed, err := svc.CleanupExpiredPending(ctx, 24*time.Hour)
	if err != nil || removed != 1 {
		t.Fatalf("CleanupExpiredPending = (%d, %v), want (1, nil)", removed, err)
	}
	if _, exists := repo.files[av.ID]; exists {
		t.Fatal("expired pending avatar should be removed")
	}
	if _, exists := repo.files[fresh.ID]; !exists {
		t.Fatal("fresh pending media should remain")
	}

	// 6. Компенсация MinIO при ошибке записи в БД
	repo.createErr = errors.New("db down")
	if _, err := svc.UploadMedia(ctx, owner1, domain.PurposeAvatar, raw); err == nil {
		t.Fatal("expected error when DB fails")
	}
	if len(store.objects) != 1 {
		t.Fatalf("expected rollback of MinIO object on DB error, objects=%d", len(store.objects))
	}
	repo.createErr = nil

	// 7. Событие user.deleted удаляет все оставшиеся файлы пользователя
	if err := svc.HandleUserDeleted(ctx, owner1); err != nil {
		t.Fatal(err)
	}
	if len(repo.files) != 0 || len(store.objects) != 0 {
		t.Fatalf("expected all user media removed, rows=%d objs=%d", len(repo.files), len(store.objects))
	}
}
