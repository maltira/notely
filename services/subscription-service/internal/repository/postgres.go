package repository

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/maltira/notely/services/subscription-service/internal/domain"
)

type PostgresRepo struct {
	pool *pgxpool.Pool
}

func NewPostgresRepo(pool *pgxpool.Pool) *PostgresRepo {
	return &PostgresRepo{pool: pool}
}

func (r *PostgresRepo) Ping(ctx context.Context) error {
	return r.pool.Ping(ctx)
}

// CreateSubscription идемпотентно добавляет подписку и возвращает true, только если запись была создана впервые.
func (r *PostgresRepo) CreateSubscription(ctx context.Context, userID, targetID string) (bool, error) {
	tag, err := r.pool.Exec(ctx, `
		INSERT INTO subscriptions (user_id, target_id)
		VALUES ($1, $2)
		ON CONFLICT (user_id, target_id) DO NOTHING`,
		userID, targetID,
	)
	if err != nil {
		return false, fmt.Errorf("insert subscription: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

func (r *PostgresRepo) DeleteSubscription(ctx context.Context, userID, targetID string) error {
	if _, err := r.pool.Exec(ctx, `
		DELETE FROM subscriptions
		WHERE user_id = $1 AND target_id = $2`,
		userID, targetID,
	); err != nil {
		return fmt.Errorf("delete subscription: %w", err)
	}
	return nil
}

func (r *PostgresRepo) ListSubscriptions(ctx context.Context, userID string, page, limit int) ([]domain.Subscription, int64, error) {
	var total int64
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM subscriptions WHERE user_id = $1`, userID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count subscriptions: %w", err)
	}

	offset := (page - 1) * limit
	rows, err := r.pool.Query(ctx, `
		SELECT user_id, target_id, created_at
		FROM subscriptions
		WHERE user_id = $1
		ORDER BY created_at DESC, target_id ASC
		LIMIT $2 OFFSET $3`,
		userID, limit, offset,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("list subscriptions: %w", err)
	}
	defer rows.Close()

	var items []domain.Subscription
	for rows.Next() {
		var s domain.Subscription
		if err := rows.Scan(&s.UserID, &s.TargetID, &s.CreatedAt); err != nil {
			return nil, 0, fmt.Errorf("scan subscription: %w", err)
		}
		items = append(items, s)
	}
	return items, total, rows.Err()
}

func (r *PostgresRepo) ListSubscribers(ctx context.Context, targetID string, page, limit int) ([]domain.Subscription, int64, error) {
	var total int64
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM subscriptions WHERE target_id = $1`, targetID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count subscribers: %w", err)
	}

	offset := (page - 1) * limit
	rows, err := r.pool.Query(ctx, `
		SELECT user_id, target_id, created_at
		FROM subscriptions
		WHERE target_id = $1
		ORDER BY created_at DESC, user_id ASC
		LIMIT $2 OFFSET $3`,
		targetID, limit, offset,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("list subscribers: %w", err)
	}
	defer rows.Close()

	var items []domain.Subscription
	for rows.Next() {
		var s domain.Subscription
		if err := rows.Scan(&s.UserID, &s.TargetID, &s.CreatedAt); err != nil {
			return nil, 0, fmt.Errorf("scan subscriber: %w", err)
		}
		items = append(items, s)
	}
	return items, total, rows.Err()
}

func (r *PostgresRepo) CheckBatchSubscribed(ctx context.Context, userID string, targetIDs []string) (map[string]bool, error) {
	out := make(map[string]bool, len(targetIDs))
	if len(targetIDs) == 0 {
		return out, nil
	}
	for _, id := range targetIDs {
		out[id] = false
	}

	rows, err := r.pool.Query(ctx, `
		SELECT target_id
		FROM subscriptions
		WHERE user_id = $1 AND target_id = ANY($2::uuid[])`,
		userID, targetIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("check batch subscribed: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var tid string
		if err := rows.Scan(&tid); err != nil {
			return nil, fmt.Errorf("scan batch subscribed: %w", err)
		}
		out[tid] = true
	}
	return out, rows.Err()
}

func (r *PostgresRepo) GetStats(ctx context.Context, userID string) (domain.Stats, error) {
	var st domain.Stats
	err := r.pool.QueryRow(ctx, `
		SELECT
			(SELECT count(*) FROM subscriptions WHERE target_id = $1),
			(SELECT count(*) FROM subscriptions WHERE user_id = $1)`,
		userID,
	).Scan(&st.FollowersCount, &st.FollowingCount)
	if err != nil {
		return domain.Stats{}, fmt.Errorf("get subscription stats: %w", err)
	}
	return st, nil
}

func (r *PostgresRepo) GetFollowingIDs(ctx context.Context, userID, cursor string, limit int) ([]string, string, bool, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if cursor != "" {
		rows, err = r.pool.Query(ctx, `
			SELECT target_id
			FROM subscriptions
			WHERE user_id = $1 AND target_id > $2::uuid
			ORDER BY target_id ASC
			LIMIT $3`,
			userID, cursor, limit+1,
		)
	} else {
		rows, err = r.pool.Query(ctx, `
			SELECT target_id
			FROM subscriptions
			WHERE user_id = $1
			ORDER BY target_id ASC
			LIMIT $2`,
			userID, limit+1,
		)
	}
	if err != nil {
		return nil, "", false, fmt.Errorf("get following ids: %w", err)
	}
	defer rows.Close()

	ids := make([]string, 0, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, "", false, fmt.Errorf("scan following id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, "", false, err
	}
	hasMore := len(ids) > limit
	if hasMore {
		ids = ids[:limit]
	}
	var nextCursor string
	if hasMore && len(ids) > 0 {
		nextCursor = ids[len(ids)-1]
	}
	return ids, nextCursor, hasMore, nil
}

func (r *PostgresRepo) GetSubscriberIDs(ctx context.Context, authorID, cursor string, limit int) ([]string, string, bool, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if cursor != "" {
		rows, err = r.pool.Query(ctx, `
			SELECT user_id
			FROM subscriptions
			WHERE target_id = $1 AND user_id > $2::uuid
			ORDER BY user_id ASC
			LIMIT $3`,
			authorID, cursor, limit+1,
		)
	} else {
		rows, err = r.pool.Query(ctx, `
			SELECT user_id
			FROM subscriptions
			WHERE target_id = $1
			ORDER BY user_id ASC
			LIMIT $2`,
			authorID, limit+1,
		)
	}
	if err != nil {
		return nil, "", false, fmt.Errorf("get subscriber ids: %w", err)
	}
	defer rows.Close()

	ids := make([]string, 0, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, "", false, fmt.Errorf("scan subscriber id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, "", false, err
	}
	hasMore := len(ids) > limit
	if hasMore {
		ids = ids[:limit]
	}
	var nextCursor string
	if hasMore && len(ids) > 0 {
		nextCursor = ids[len(ids)-1]
	}
	return ids, nextCursor, hasMore, nil
}

func (r *PostgresRepo) DeleteByUserID(ctx context.Context, userID string) error {
	if _, err := r.pool.Exec(ctx, `DELETE FROM subscriptions WHERE user_id = $1 OR target_id = $1`, userID); err != nil {
		return fmt.Errorf("delete subscriptions by user: %w", err)
	}
	return nil
}
