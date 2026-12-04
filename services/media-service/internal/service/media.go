package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/maltira/notely/pkg/apperr"
	"github.com/maltira/notely/pkg/logger"
	"github.com/maltira/notely/services/media-service/internal/domain"
	"github.com/maltira/notely/services/media-service/internal/processor"
	"github.com/maltira/notely/services/media-service/internal/repository"
)

const (
	cleanupBatchSize   = 100
	cleanupMaxBatches  = 100
	deleteWorkersLimit = 4
)

type MediaRepository interface {
	Create(ctx context.Context, f *domain.MediaFile) (*domain.MediaFile, error)
	Attach(ctx context.Context, uploaderID, entityOwnerID, entityID string, purpose domain.Purpose, mediaIDs []string) ([]repository.StoredObject, error)
	ListByEntityAndIDs(ctx context.Context, ownerID, entityID string, purpose domain.Purpose, mediaIDs []string) ([]repository.StoredObject, error)
	ListByOwnerAndIDs(ctx context.Context, ownerID string, mediaIDs []string) ([]repository.StoredObject, error)
	ListByOwnerBatch(ctx context.Context, ownerID string, limit int) ([]repository.StoredObject, error)
	ListByPublication(ctx context.Context, pubID, authorID string, mediaIDs []string) ([]repository.StoredObject, error)
	ClaimExpiredPending(ctx context.Context, olderThan time.Time, limit int) ([]repository.StoredObject, error)
	DeleteByIDs(ctx context.Context, ids []string) error
	DeleteClaimedByIDs(ctx context.Context, ids []string) error
}

type ObjectStorage interface {
	PutObject(ctx context.Context, bucket, objectKey string, data []byte, contentType string) error
	RemoveObject(ctx context.Context, bucket, objectKey string) error
}

type MediaService struct {
	repo          MediaRepository
	storage       ObjectStorage
	avatarsBucket string
	pubsBucket    string
	publicPrefix  string
	log           *slog.Logger
	procSem       chan struct{}
}

func NewMediaService(
	repo MediaRepository,
	storage ObjectStorage,
	avatarsBucket, pubsBucket, publicPrefix string,
	log *slog.Logger,
) *MediaService {
	if log == nil {
		log = slog.Default()
	}
	maxConc := min(max(runtime.GOMAXPROCS(0), 1), 4)
	return &MediaService{
		repo:          repo,
		storage:       storage,
		avatarsBucket: avatarsBucket,
		pubsBucket:    pubsBucket,
		publicPrefix:  strings.TrimRight(publicPrefix, "/"),
		log:           log,
		procSem:       make(chan struct{}, maxConc),
	}
}

func (s *MediaService) UploadMedia(ctx context.Context, ownerID string, purpose domain.Purpose, raw []byte) (*domain.MediaFile, error) {
	uid, err := parseUUID(ownerID, "owner_id")
	if err != nil {
		return nil, err
	}

	bucket, err := s.bucketForPurpose(purpose)
	if err != nil {
		return nil, err
	}

	// ограничиваем число одновременно декодируемых изображений для защиты от OOM
	select {
	case s.procSem <- struct{}{}:
		defer func() { <-s.procSem }()
	case <-ctx.Done():
		return nil, apperr.Unavailable("Сервис обработки изображений перегружен, попробуйте позже", ctx.Err())
	}

	processed, err := processor.ProcessImage(raw, purpose)
	if err != nil {
		return nil, err
	}

	mediaID := uuid.NewString()
	objectKey := fmt.Sprintf("%s/%s.webp", uid, mediaID)

	if err := s.storage.PutObject(ctx, bucket, objectKey, processed.Data, processed.MimeType); err != nil {
		return nil, apperr.Internal("Не удалось сохранить медиафайл в хранилище", err)
	}

	created, err := s.repo.Create(ctx, &domain.MediaFile{
		ID:        mediaID,
		OwnerID:   uid,
		Bucket:    bucket,
		ObjectKey: objectKey,
		Purpose:   purpose,
		MimeType:  processed.MimeType,
		SizeBytes: processed.SizeBytes,
	})
	if err != nil {
		// компенсируем неудачную запись в БД независимым контекстом, чтобы отменённый ctx не сорвал откат MinIO
		rmCtx, rmCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		rmErr := s.storage.RemoveObject(rmCtx, bucket, objectKey)
		rmCancel()
		if rmErr != nil {
			logger.FromContext(ctx, s.log).Warn("failed to rollback object in storage after db error",
				slog.String("bucket", bucket),
				slog.String("object_key", objectKey),
				slog.String("error", rmErr.Error()),
			)
		}
		return nil, apperr.Internal("Не удалось сохранить метаданные медиафайла", err)
	}

	created.URL = s.buildPublicURL(created.Bucket, created.ObjectKey)
	return created, nil
}

func (s *MediaService) AttachMedia(ctx context.Context, uploaderID, entityOwnerID, entityID string, purpose domain.Purpose, mediaIDs []string) (map[string]string, error) {
	uid, err := parseUUID(uploaderID, "owner_id")
	if err != nil {
		return nil, err
	}
	eOwnerID := uid
	if strings.TrimSpace(entityOwnerID) != "" {
		eOwnerID, err = parseUUID(entityOwnerID, "entity_owner_id")
		if err != nil {
			return nil, err
		}
	}
	eid, err := parseUUID(entityID, "entity_id")
	if err != nil {
		return nil, err
	}
	if _, err := s.bucketForPurpose(purpose); err != nil {
		return nil, err
	}
	ids, err := normalizeUUIDs(mediaIDs, "media_ids")
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return map[string]string{}, nil
	}

	objects, err := s.repo.Attach(ctx, uid, eOwnerID, eid, purpose, ids)
	if err != nil {
		if errors.Is(err, repository.ErrInvalidMediaAttach) {
			return nil, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Один или несколько медиафайлов недоступны для привязки")
		}
		return nil, apperr.Internal("Не удалось привязать медиафайлы", err)
	}

	urls := make(map[string]string, len(objects))
	for _, obj := range objects {
		urls[obj.ID] = s.buildPublicURL(obj.Bucket, obj.ObjectKey)
	}
	return urls, nil
}

func (s *MediaService) DetachMedia(ctx context.Context, ownerID, entityID string, purpose domain.Purpose, mediaIDs []string) error {
	uid, err := parseUUID(ownerID, "owner_id")
	if err != nil {
		return err
	}
	eid, err := parseUUID(entityID, "entity_id")
	if err != nil {
		return err
	}
	if _, err := s.bucketForPurpose(purpose); err != nil {
		return err
	}
	ids, err := normalizeUUIDs(mediaIDs, "media_ids")
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}

	objects, err := s.repo.ListByEntityAndIDs(ctx, uid, eid, purpose, ids)
	if err != nil {
		return apperr.Internal("Не удалось получить медиафайлы для удаления", err)
	}
	if err := s.removeObjectsAndRows(ctx, objects); err != nil {
		return apperr.Internal("Не удалось удалить отвязанные медиафайлы", err)
	}
	return nil
}

func (s *MediaService) DeleteMedia(ctx context.Context, ownerID, mediaID string) error {
	uid, err := parseUUID(ownerID, "owner_id")
	if err != nil {
		return err
	}
	mid, err := parseUUID(mediaID, "media_id")
	if err != nil {
		return err
	}
	objects, err := s.repo.ListByOwnerAndIDs(ctx, uid, []string{mid})
	if err != nil {
		return apperr.Internal("Не удалось получить медиафайл для удаления", err)
	}
	if err := s.removeObjectsAndRows(ctx, objects); err != nil {
		return apperr.Internal("Не удалось удалить медиафайл", err)
	}
	return nil
}

func (s *MediaService) HandlePublicationDeleted(ctx context.Context, pubID, authorID string, mediaIDs []string) error {
	pid, err := uuid.Parse(pubID)
	if err != nil {
		logger.FromContext(ctx, s.log).Warn("skipping publication.deleted with invalid publication_id", slog.String("publication_id", pubID))
		return nil
	}
	aid, err := uuid.Parse(authorID)
	if err != nil {
		logger.FromContext(ctx, s.log).Warn("skipping publication.deleted with invalid author_id", slog.String("author_id", authorID))
		return nil
	}
	validIDs := filterValidUUIDs(mediaIDs)

	objects, err := s.repo.ListByPublication(ctx, pid.String(), aid.String(), validIDs)
	if err != nil {
		return err
	}
	return s.removeObjectsAndRows(ctx, objects)
}

func (s *MediaService) HandleUserDeleted(ctx context.Context, userID string) error {
	uid, err := uuid.Parse(userID)
	if err != nil {
		logger.FromContext(ctx, s.log).Warn("skipping user.deleted with invalid user_id", slog.String("user_id", userID))
		return nil
	}
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		objects, err := s.repo.ListByOwnerBatch(ctx, uid.String(), cleanupBatchSize)
		if err != nil {
			return err
		}
		if len(objects) == 0 {
			return nil
		}
		if err := s.removeObjectsAndRows(ctx, objects); err != nil {
			return err
		}
		if len(objects) < cleanupBatchSize {
			return nil
		}
	}
}

// CleanupExpiredPending атомарно резервирует просроченные pending-файлы в статус 'deleting',
// затем удаляет их из MinIO и БД.
func (s *MediaService) CleanupExpiredPending(ctx context.Context, ttl time.Duration) (int, error) {
	cutoff := time.Now().UTC().Add(-ttl)
	totalRemoved := 0
	for range cleanupMaxBatches {
		if ctx.Err() != nil {
			return totalRemoved, ctx.Err()
		}
		objects, err := s.repo.ClaimExpiredPending(ctx, cutoff, cleanupBatchSize)
		if err != nil {
			return totalRemoved, err
		}
		if len(objects) == 0 {
			break
		}
		removed, rmErr := s.removeObjects(ctx, objects)
		if len(removed) > 0 {
			dbCtx, dbCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			dbErr := s.repo.DeleteClaimedByIDs(dbCtx, removed)
			dbCancel()
			if dbErr != nil {
				return totalRemoved, dbErr
			}
			totalRemoved += len(removed)
		}
		if rmErr != nil {
			return totalRemoved, rmErr
		}
		if len(objects) < cleanupBatchSize {
			break
		}
	}
	return totalRemoved, nil
}

func (s *MediaService) removeObjectsAndRows(ctx context.Context, objects []repository.StoredObject) error {
	if len(objects) == 0 {
		return nil
	}
	removed, rmErr := s.removeObjects(ctx, objects)
	if len(removed) > 0 {
		// фиксируем удаление уже убранных из MinIO строк даже если ctx был отменён при shutdown
		dbCtx, dbCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		dbErr := s.repo.DeleteByIDs(dbCtx, removed)
		dbCancel()
		if dbErr != nil {
			return dbErr
		}
	}
	return rmErr
}

func (s *MediaService) removeObjects(ctx context.Context, objects []repository.StoredObject) ([]string, error) {
	if len(objects) == 0 {
		return nil, nil
	}
	if len(objects) == 1 {
		obj := objects[0]
		if err := s.storage.RemoveObject(ctx, obj.Bucket, obj.ObjectKey); err != nil {
			logger.FromContext(ctx, s.log).Error("failed to remove object from storage",
				slog.String("media_id", obj.ID),
				slog.String("bucket", obj.Bucket),
				slog.String("object_key", obj.ObjectKey),
				slog.String("error", err.Error()),
			)
			return nil, err
		}
		return []string{obj.ID}, nil
	}

	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		removed  = make([]string, 0, len(objects))
		firstErr error
		sem      = make(chan struct{}, deleteWorkersLimit)
	)
	for _, obj := range objects {
		wg.Add(1)
		sem <- struct{}{}
		go func(o repository.StoredObject) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := s.storage.RemoveObject(ctx, o.Bucket, o.ObjectKey); err != nil {
				logger.FromContext(ctx, s.log).Error("failed to remove object from storage",
					slog.String("media_id", o.ID),
					slog.String("bucket", o.Bucket),
					slog.String("object_key", o.ObjectKey),
					slog.String("error", err.Error()),
				)
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				return
			}
			mu.Lock()
			removed = append(removed, o.ID)
			mu.Unlock()
		}(obj)
	}
	wg.Wait()
	return removed, firstErr
}

func (s *MediaService) bucketForPurpose(p domain.Purpose) (string, error) {
	switch p {
	case domain.PurposeAvatar:
		return s.avatarsBucket, nil
	case domain.PurposePublication:
		return s.pubsBucket, nil
	default:
		return "", apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректное назначение медиафайла")
	}
}

func (s *MediaService) buildPublicURL(bucket, objectKey string) string {
	return fmt.Sprintf("%s/%s/%s", s.publicPrefix, bucket, objectKey)
}

func parseUUID(val, field string) (string, error) {
	u, err := uuid.Parse(val)
	if err != nil {
		return "", apperr.InvalidArgument(apperr.ReasonInvalidArgument, fmt.Sprintf("Некорректный UUID в поле %s", field))
	}
	return u.String(), nil
}

func normalizeUUIDs(raw []string, field string) ([]string, error) {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		canonical, err := parseUUID(trimmed, field)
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

func filterValidUUIDs(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if u, err := uuid.Parse(strings.TrimSpace(item)); err == nil {
			c := u.String()
			if _, dup := seen[c]; !dup {
				seen[c] = struct{}{}
				out = append(out, c)
			}
		}
	}
	return out
}
