package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/maltira/notely/pkg/apperr"
	"github.com/maltira/notely/pkg/logger"
	"github.com/maltira/notely/services/media-service/internal/domain"
	"github.com/maltira/notely/services/media-service/internal/processor"
	"github.com/maltira/notely/services/media-service/internal/repository"
)

const (
	cleanupBatchSize  = 100
	cleanupMaxBatches = 100
)

type MediaRepository interface {
	Create(ctx context.Context, f *domain.MediaFile) (*domain.MediaFile, error)
	Attach(ctx context.Context, ownerID, entityID string, mediaIDs []string) error
	ListByOwnerAndIDs(ctx context.Context, ownerID string, mediaIDs []string) ([]repository.StoredObject, error)
	ListByOwner(ctx context.Context, ownerID string) ([]repository.StoredObject, error)
	ListByPublication(ctx context.Context, pubID, authorID string, mediaIDs []string) ([]repository.StoredObject, error)
	ListExpiredPending(ctx context.Context, olderThan time.Time, limit int) ([]repository.StoredObject, error)
	DeleteByIDs(ctx context.Context, ids []string) error
	DeletePendingByIDs(ctx context.Context, ids []string) error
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
	return &MediaService{
		repo:          repo,
		storage:       storage,
		avatarsBucket: avatarsBucket,
		pubsBucket:    pubsBucket,
		publicPrefix:  strings.TrimRight(publicPrefix, "/"),
		log:           log,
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
		// компенсируем неудачную запись в БД, чтобы не оставлять осиротевший объект в MinIO
		if rmErr := s.storage.RemoveObject(ctx, bucket, objectKey); rmErr != nil {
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

func (s *MediaService) AttachMedia(ctx context.Context, ownerID, entityID string, mediaIDs []string) error {
	uid, err := parseUUID(ownerID, "owner_id")
	if err != nil {
		return err
	}
	eid, err := parseUUID(entityID, "entity_id")
	if err != nil {
		return err
	}
	ids, err := normalizeUUIDs(mediaIDs, "media_ids")
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	if err := s.repo.Attach(ctx, uid, eid, ids); err != nil {
		return apperr.Internal("Не удалось привязать медиафайлы", err)
	}
	return nil
}

func (s *MediaService) DetachMedia(ctx context.Context, ownerID string, mediaIDs []string) error {
	uid, err := parseUUID(ownerID, "owner_id")
	if err != nil {
		return err
	}
	ids, err := normalizeUUIDs(mediaIDs, "media_ids")
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}

	objects, err := s.repo.ListByOwnerAndIDs(ctx, uid, ids)
	if err != nil {
		return apperr.Internal("Не удалось получить медиафайлы для удаления", err)
	}
	if err := s.removeObjectsAndRows(ctx, objects, false); err != nil {
		return apperr.Internal("Не удалось удалить отвязанные медиафайлы", err)
	}
	return nil
}

func (s *MediaService) DeleteMedia(ctx context.Context, ownerID, mediaID string) error {
	if _, err := parseUUID(mediaID, "media_id"); err != nil {
		return err
	}
	return s.DetachMedia(ctx, ownerID, []string{mediaID})
}

func (s *MediaService) HandlePublicationDeleted(ctx context.Context, pubID, authorID string, mediaIDs []string) error {
	pid, err := uuid.Parse(pubID)
	if err != nil {
		return nil
	}
	aid, err := uuid.Parse(authorID)
	if err != nil {
		return nil
	}
	validIDs := filterValidUUIDs(mediaIDs)

	objects, err := s.repo.ListByPublication(ctx, pid.String(), aid.String(), validIDs)
	if err != nil {
		return err
	}
	return s.removeObjectsAndRows(ctx, objects, false)
}

func (s *MediaService) HandleUserDeleted(ctx context.Context, userID string) error {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return nil
	}
	objects, err := s.repo.ListByOwner(ctx, uid.String())
	if err != nil {
		return err
	}
	return s.removeObjectsAndRows(ctx, objects, false)
}

// CleanupExpiredPending удаляет просроченные непривязанные (pending) файлы из MinIO и БД.
func (s *MediaService) CleanupExpiredPending(ctx context.Context, ttl time.Duration) (int, error) {
	cutoff := time.Now().UTC().Add(-ttl)
	totalRemoved := 0
	for range cleanupMaxBatches {
		if ctx.Err() != nil {
			return totalRemoved, ctx.Err()
		}
		objects, err := s.repo.ListExpiredPending(ctx, cutoff, cleanupBatchSize)
		if err != nil {
			return totalRemoved, err
		}
		if len(objects) == 0 {
			break
		}
		removed, rmErr := s.removeObjects(ctx, objects)
		if len(removed) > 0 {
			if err := s.repo.DeletePendingByIDs(ctx, removed); err != nil {
				return totalRemoved, err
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

func (s *MediaService) removeObjectsAndRows(ctx context.Context, objects []repository.StoredObject, pendingOnly bool) error {
	if len(objects) == 0 {
		return nil
	}
	removed, rmErr := s.removeObjects(ctx, objects)
	if len(removed) > 0 {
		var dbErr error
		if pendingOnly {
			dbErr = s.repo.DeletePendingByIDs(ctx, removed)
		} else {
			dbErr = s.repo.DeleteByIDs(ctx, removed)
		}
		if dbErr != nil {
			return dbErr
		}
	}
	return rmErr
}

func (s *MediaService) removeObjects(ctx context.Context, objects []repository.StoredObject) ([]string, error) {
	removed := make([]string, 0, len(objects))
	var firstErr error
	for _, obj := range objects {
		if err := s.storage.RemoveObject(ctx, obj.Bucket, obj.ObjectKey); err != nil {
			logger.FromContext(ctx, s.log).Error("failed to remove object from storage",
				slog.String("media_id", obj.ID),
				slog.String("bucket", obj.Bucket),
				slog.String("object_key", obj.ObjectKey),
				slog.String("error", err.Error()),
			)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		removed = append(removed, obj.ID)
	}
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
