package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/maltira/notely/services/media-service/internal/domain"
)

var ErrInvalidMediaAttach = errors.New("media files not found, foreign, wrong purpose or already attached to another entity")

type StoredObject struct {
	ID        string
	Bucket    string
	ObjectKey string
}

type PostgresRepo struct {
	pool *pgxpool.Pool
}

func NewPostgresRepo(pool *pgxpool.Pool) *PostgresRepo {
	return &PostgresRepo{pool: pool}
}

func (r *PostgresRepo) Ping(ctx context.Context) error {
	return r.pool.Ping(ctx)
}

func (r *PostgresRepo) Create(ctx context.Context, f *domain.MediaFile) (*domain.MediaFile, error) {
	var created domain.MediaFile
	var purpose, status string
	err := r.pool.QueryRow(ctx, `
		INSERT INTO media_files (id, owner_id, bucket, object_key, purpose, mime_type, size_bytes, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, owner_id, bucket, object_key, purpose, mime_type, size_bytes, status, entity_id, created_at`,
		f.ID, f.OwnerID, f.Bucket, f.ObjectKey, string(f.Purpose), f.MimeType, f.SizeBytes, string(domain.StatusPending),
	).Scan(
		&created.ID, &created.OwnerID, &created.Bucket, &created.ObjectKey,
		&purpose, &created.MimeType, &created.SizeBytes, &status, &created.EntityID, &created.CreatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("insert media file: %w", err)
	}
	created.Purpose = domain.Purpose(purpose)
	created.Status = domain.Status(status)
	return &created, nil
}

// Attach атомарно проверяет существование, владельца, purpose и статус всех mediaIDs под FOR UPDATE,
// переводит pending-файлы в attached (с переносом owner_id на entityOwnerID) и возвращает их метаданные.
func (r *PostgresRepo) Attach(ctx context.Context, uploaderID, entityOwnerID, entityID string, purpose domain.Purpose, mediaIDs []string) ([]StoredObject, error) {
	if len(mediaIDs) == 0 {
		return nil, nil
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin attach media tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		SELECT id, owner_id, bucket, object_key, purpose, status, entity_id
		FROM media_files
		WHERE id = ANY($1::uuid[])
		ORDER BY id ASC
		FOR UPDATE`,
		mediaIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("lock media files for attach: %w", err)
	}

	objects := make([]StoredObject, 0, len(mediaIDs))
	pendingIDs := make([]string, 0, len(mediaIDs))
	for rows.Next() {
		var (
			id, ownerID, bucket, objectKey, rowPurpose, rowStatus string
			rowEntityID                                           *string
		)
		if err := rows.Scan(&id, &ownerID, &bucket, &objectKey, &rowPurpose, &rowStatus, &rowEntityID); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan media for attach: %w", err)
		}
		if domain.Purpose(rowPurpose) != purpose {
			rows.Close()
			return nil, ErrInvalidMediaAttach
		}
		switch domain.Status(rowStatus) {
		case domain.StatusPending:
			if ownerID != uploaderID && ownerID != entityOwnerID {
				rows.Close()
				return nil, ErrInvalidMediaAttach
			}
			pendingIDs = append(pendingIDs, id)
		case domain.StatusAttached:
			if rowEntityID == nil || *rowEntityID != entityID {
				rows.Close()
				return nil, ErrInvalidMediaAttach
			}
		default:
			rows.Close()
			return nil, ErrInvalidMediaAttach
		}
		objects = append(objects, StoredObject{ID: id, Bucket: bucket, ObjectKey: objectKey})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(objects) != len(mediaIDs) {
		return nil, ErrInvalidMediaAttach
	}

	if len(pendingIDs) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE media_files
			SET status = 'attached', entity_id = $1, owner_id = $2
			WHERE id = ANY($3::uuid[]) AND status = 'pending'`,
			entityID, entityOwnerID, pendingIDs,
		); err != nil {
			return nil, fmt.Errorf("attach media files: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit attach media tx: %w", err)
	}
	return objects, nil
}

func (r *PostgresRepo) ListByEntityAndIDs(ctx context.Context, ownerID, entityID string, purpose domain.Purpose, mediaIDs []string) ([]StoredObject, error) {
	if len(mediaIDs) == 0 {
		return nil, nil
	}
	rows, err := r.pool.Query(ctx, `
		SELECT id, bucket, object_key
		FROM media_files
		WHERE owner_id = $1
		  AND entity_id = $2
		  AND purpose = $3
		  AND id = ANY($4::uuid[])`,
		ownerID, entityID, string(purpose), mediaIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("list media by entity and ids: %w", err)
	}
	defer rows.Close()
	return scanStoredObjects(rows)
}

func (r *PostgresRepo) ListByOwnerAndIDs(ctx context.Context, ownerID string, mediaIDs []string) ([]StoredObject, error) {
	if len(mediaIDs) == 0 {
		return nil, nil
	}
	rows, err := r.pool.Query(ctx, `
		SELECT id, bucket, object_key
		FROM media_files
		WHERE owner_id = $1 AND id = ANY($2::uuid[])`,
		ownerID, mediaIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("list media by owner and ids: %w", err)
	}
	defer rows.Close()
	return scanStoredObjects(rows)
}

func (r *PostgresRepo) ListByOwnerBatch(ctx context.Context, ownerID string, limit int) ([]StoredObject, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, bucket, object_key
		FROM media_files
		WHERE owner_id = $1
		ORDER BY id ASC
		LIMIT $2`,
		ownerID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list media batch by owner: %w", err)
	}
	defer rows.Close()
	return scanStoredObjects(rows)
}

func (r *PostgresRepo) ListByPublication(ctx context.Context, pubID, authorID string, mediaIDs []string) ([]StoredObject, error) {
	if mediaIDs == nil {
		mediaIDs = []string{}
	}
	rows, err := r.pool.Query(ctx, `
		SELECT id, bucket, object_key
		FROM media_files
		WHERE entity_id = $1
		   OR (owner_id = $2 AND status = 'pending' AND purpose = 'publication' AND id = ANY($3::uuid[]))`,
		pubID, authorID, mediaIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("list media by publication: %w", err)
	}
	defer rows.Close()
	return scanStoredObjects(rows)
}

// ClaimExpiredPending атомарно резервирует просроченные pending-файлы (и незавершённые deleting)
// в статус 'deleting' до физического удаления из MinIO, исключая гонку с AttachMedia.
func (r *PostgresRepo) ClaimExpiredPending(ctx context.Context, olderThan time.Time, limit int) ([]StoredObject, error) {
	rows, err := r.pool.Query(ctx, `
		UPDATE media_files
		SET status = 'deleting'
		WHERE id IN (
			SELECT id
			FROM media_files
			WHERE status IN ('pending', 'deleting') AND created_at < $1
			ORDER BY created_at ASC
			LIMIT $2
			FOR UPDATE SKIP LOCKED
		)
		RETURNING id, bucket, object_key`,
		olderThan, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("claim expired pending media: %w", err)
	}
	defer rows.Close()
	return scanStoredObjects(rows)
}

func (r *PostgresRepo) DeleteByIDs(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := r.pool.Exec(ctx, `DELETE FROM media_files WHERE id = ANY($1::uuid[])`, ids); err != nil {
		return fmt.Errorf("delete media rows: %w", err)
	}
	return nil
}

func (r *PostgresRepo) DeleteClaimedByIDs(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := r.pool.Exec(ctx, `DELETE FROM media_files WHERE status = 'deleting' AND id = ANY($1::uuid[])`, ids); err != nil {
		return fmt.Errorf("delete claimed media rows: %w", err)
	}
	return nil
}

func scanStoredObjects(rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}) ([]StoredObject, error) {
	var out []StoredObject
	for rows.Next() {
		var o StoredObject
		if err := rows.Scan(&o.ID, &o.Bucket, &o.ObjectKey); err != nil {
			return nil, fmt.Errorf("scan stored object: %w", err)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}
