package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/maltira/notely/services/media-service/internal/domain"
)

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

func (r *PostgresRepo) Attach(ctx context.Context, ownerID, entityID string, mediaIDs []string) error {
	if len(mediaIDs) == 0 {
		return nil
	}
	if _, err := r.pool.Exec(ctx, `
		UPDATE media_files
		SET status = 'attached', entity_id = $1
		WHERE owner_id = $2
		  AND id = ANY($3::uuid[])
		  AND (status = 'pending' OR entity_id = $1)`,
		entityID, ownerID, mediaIDs,
	); err != nil {
		return fmt.Errorf("attach media files: %w", err)
	}
	return nil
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

func (r *PostgresRepo) ListByOwner(ctx context.Context, ownerID string) ([]StoredObject, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, bucket, object_key
		FROM media_files
		WHERE owner_id = $1`,
		ownerID,
	)
	if err != nil {
		return nil, fmt.Errorf("list media by owner: %w", err)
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
		   OR (owner_id = $2 AND id = ANY($3::uuid[]))`,
		pubID, authorID, mediaIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("list media by publication: %w", err)
	}
	defer rows.Close()
	return scanStoredObjects(rows)
}

func (r *PostgresRepo) ListExpiredPending(ctx context.Context, olderThan time.Time, limit int) ([]StoredObject, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, bucket, object_key
		FROM media_files
		WHERE status = 'pending' AND created_at < $1
		ORDER BY created_at ASC
		LIMIT $2`,
		olderThan, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list expired pending media: %w", err)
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

func (r *PostgresRepo) DeletePendingByIDs(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := r.pool.Exec(ctx, `DELETE FROM media_files WHERE status = 'pending' AND id = ANY($1::uuid[])`, ids); err != nil {
		return fmt.Errorf("delete pending media rows: %w", err)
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
