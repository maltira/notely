package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/maltira/notely/services/notification-service/internal/domain"
)

var ErrNotFound = errors.New("notification not found")

type PostgresRepo struct {
	pool *pgxpool.Pool
}

func NewPostgresRepo(pool *pgxpool.Pool) *PostgresRepo {
	return &PostgresRepo{pool: pool}
}

func (r *PostgresRepo) Ping(ctx context.Context) error {
	return r.pool.Ping(ctx)
}

// CreateIfNotExists идемпотентно сохраняет уведомление по (event_id, recipient_id).
// Если запись уже существовала, возвращает (nil, false, nil).
func (r *PostgresRepo) CreateIfNotExists(ctx context.Context, n *domain.Notification) (*domain.Notification, bool, error) {
	payload := n.PayloadJSON
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	var created domain.Notification
	var nType string
	err := r.pool.QueryRow(ctx, `
		INSERT INTO notifications (event_id, recipient_id, actor_id, type, entity_id, payload)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb)
		ON CONFLICT (event_id, recipient_id) DO NOTHING
		RETURNING id, event_id, recipient_id, actor_id, type, entity_id, payload, is_read, created_at`,
		n.EventID, n.RecipientID, n.ActorID, string(n.Type), n.EntityID, string(payload),
	).Scan(
		&created.ID, &created.EventID, &created.RecipientID, &created.ActorID,
		&nType, &created.EntityID, &created.PayloadJSON, &created.IsRead, &created.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("insert notification: %w", err)
	}
	created.Type = domain.NotificationType(nType)
	return &created, true, nil
}

// CreateBatchIfNotExists батчем вставляет уведомления для списка получателей одного события (publication.published).
func (r *PostgresRepo) CreateBatchIfNotExists(ctx context.Context, eventID, actorID, entityID string, nType domain.NotificationType, payloadJSON []byte, recipientIDs []string) ([]domain.Notification, error) {
	if len(recipientIDs) == 0 {
		return nil, nil
	}
	if len(payloadJSON) == 0 {
		payloadJSON = []byte("{}")
	}
	rows, err := r.pool.Query(ctx, `
		INSERT INTO notifications (event_id, recipient_id, actor_id, type, entity_id, payload)
		SELECT $1::uuid, r_id, $2::uuid, $3, $4::uuid, $5::jsonb
		FROM unnest($6::uuid[]) AS r_id
		ON CONFLICT (event_id, recipient_id) DO NOTHING
		RETURNING id, event_id, recipient_id, actor_id, type, entity_id, payload, is_read, created_at`,
		eventID, actorID, string(nType), entityID, string(payloadJSON), recipientIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("batch insert notifications: %w", err)
	}
	defer rows.Close()

	var inserted []domain.Notification
	for rows.Next() {
		var n domain.Notification
		var t string
		if err := rows.Scan(&n.ID, &n.EventID, &n.RecipientID, &n.ActorID, &t, &n.EntityID, &n.PayloadJSON, &n.IsRead, &n.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan inserted notification: %w", err)
		}
		n.Type = domain.NotificationType(t)
		inserted = append(inserted, n)
	}
	return inserted, rows.Err()
}

func (r *PostgresRepo) List(ctx context.Context, userID string, page, limit int, unreadOnly bool) ([]domain.Notification, int64, int64, error) {
	var unreadCount int64
	if err := r.pool.QueryRow(ctx, `
		SELECT count(*)
		FROM notifications
		WHERE recipient_id = $1 AND is_read = false`, userID,
	).Scan(&unreadCount); err != nil {
		return nil, 0, 0, fmt.Errorf("count unread notifications: %w", err)
	}

	total := unreadCount
	if !unreadOnly {
		if err := r.pool.QueryRow(ctx, `
			SELECT count(*)
			FROM notifications
			WHERE recipient_id = $1`, userID,
		).Scan(&total); err != nil {
			return nil, 0, 0, fmt.Errorf("count notifications: %w", err)
		}
	}
	if total == 0 {
		return []domain.Notification{}, 0, unreadCount, nil
	}

	cond := "recipient_id = $1"
	if unreadOnly {
		cond += " AND is_read = false"
	}
	offset := (page - 1) * limit
	rows, err := r.pool.Query(ctx, `
		SELECT id, event_id, recipient_id, actor_id, type, entity_id, payload, is_read, created_at
		FROM notifications
		WHERE `+cond+`
		ORDER BY created_at DESC, id ASC
		LIMIT $2 OFFSET $3`,
		userID, limit, offset,
	)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("list notifications: %w", err)
	}
	defer rows.Close()

	items := make([]domain.Notification, 0, limit)
	for rows.Next() {
		var n domain.Notification
		var t string
		if err := rows.Scan(&n.ID, &n.EventID, &n.RecipientID, &n.ActorID, &t, &n.EntityID, &n.PayloadJSON, &n.IsRead, &n.CreatedAt); err != nil {
			return nil, 0, 0, fmt.Errorf("scan notification: %w", err)
		}
		n.Type = domain.NotificationType(t)
		items = append(items, n)
	}
	return items, total, unreadCount, rows.Err()
}

func (r *PostgresRepo) GetUnreadCount(ctx context.Context, userID string) (int64, error) {
	var cnt int64
	if err := r.pool.QueryRow(ctx, `
		SELECT count(*)
		FROM notifications
		WHERE recipient_id = $1 AND is_read = false`, userID,
	).Scan(&cnt); err != nil {
		return 0, fmt.Errorf("get unread count: %w", err)
	}
	return cnt, nil
}

func (r *PostgresRepo) MarkAsRead(ctx context.Context, userID, notificationID string) error {
	tag, err := r.pool.Exec(ctx, `
		UPDATE notifications
		SET is_read = true
		WHERE id = $1 AND recipient_id = $2`,
		notificationID, userID,
	)
	if err != nil {
		return fmt.Errorf("mark notification as read: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *PostgresRepo) MarkAllAsRead(ctx context.Context, userID string) error {
	if _, err := r.pool.Exec(ctx, `
		UPDATE notifications
		SET is_read = true
		WHERE recipient_id = $1 AND is_read = false`,
		userID,
	); err != nil {
		return fmt.Errorf("mark all notifications as read: %w", err)
	}
	return nil
}

func (r *PostgresRepo) GetPreferences(ctx context.Context, userID string) (domain.Preferences, error) {
	var p domain.Preferences
	err := r.pool.QueryRow(ctx, `
		SELECT user_id, on_new_subscriber, on_new_publication, on_publication_favorited, sound_enabled, updated_at
		FROM notification_preferences
		WHERE user_id = $1`, userID,
	).Scan(&p.UserID, &p.OnNewSubscriber, &p.OnNewPublication, &p.OnPublicationFavorited, &p.SoundEnabled, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.DefaultPreferences(userID), nil
	}
	if err != nil {
		return domain.Preferences{}, fmt.Errorf("get notification preferences: %w", err)
	}
	return p, nil
}

func (r *PostgresRepo) UpdatePreferences(ctx context.Context, userID string, patch domain.PreferencesPatch) (domain.Preferences, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return domain.Preferences{}, fmt.Errorf("begin update preferences tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// гарантируем наличие строки настроек перед атомарным обновлением
	if _, err := tx.Exec(ctx, `
		INSERT INTO notification_preferences (user_id)
		VALUES ($1)
		ON CONFLICT (user_id) DO NOTHING`, userID,
	); err != nil {
		return domain.Preferences{}, fmt.Errorf("ensure notification preferences row: %w", err)
	}

	var cur domain.Preferences
	if err := tx.QueryRow(ctx, `
		SELECT user_id, on_new_subscriber, on_new_publication, on_publication_favorited, sound_enabled, updated_at
		FROM notification_preferences
		WHERE user_id = $1
		FOR UPDATE`, userID,
	).Scan(&cur.UserID, &cur.OnNewSubscriber, &cur.OnNewPublication, &cur.OnPublicationFavorited, &cur.SoundEnabled, &cur.UpdatedAt); err != nil {
		return domain.Preferences{}, fmt.Errorf("lock notification preferences: %w", err)
	}

	if patch.OnNewSubscriber != nil {
		cur.OnNewSubscriber = *patch.OnNewSubscriber
	}
	if patch.OnNewPublication != nil {
		cur.OnNewPublication = *patch.OnNewPublication
	}
	if patch.OnPublicationFavorited != nil {
		cur.OnPublicationFavorited = *patch.OnPublicationFavorited
	}
	if patch.SoundEnabled != nil {
		cur.SoundEnabled = *patch.SoundEnabled
	}

	if err := tx.QueryRow(ctx, `
		UPDATE notification_preferences
		SET on_new_subscriber = $2,
		    on_new_publication = $3,
		    on_publication_favorited = $4,
		    sound_enabled = $5,
		    updated_at = now()
		WHERE user_id = $1
		RETURNING user_id, on_new_subscriber, on_new_publication, on_publication_favorited, sound_enabled, updated_at`,
		userID, cur.OnNewSubscriber, cur.OnNewPublication, cur.OnPublicationFavorited, cur.SoundEnabled,
	).Scan(&cur.UserID, &cur.OnNewSubscriber, &cur.OnNewPublication, &cur.OnPublicationFavorited, &cur.SoundEnabled, &cur.UpdatedAt); err != nil {
		return domain.Preferences{}, fmt.Errorf("update notification preferences: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return domain.Preferences{}, fmt.Errorf("commit update preferences tx: %w", err)
	}
	return cur, nil
}

// GetDisabledUsersForPublication возвращает множество пользователей, отключивших уведомления о новых публикациях.
func (r *PostgresRepo) GetDisabledUsersForPublication(ctx context.Context, userIDs []string) (map[string]bool, error) {
	out := make(map[string]bool)
	if len(userIDs) == 0 {
		return out, nil
	}
	rows, err := r.pool.Query(ctx, `
		SELECT user_id
		FROM notification_preferences
		WHERE user_id = ANY($1::uuid[]) AND on_new_publication = false`,
		userIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("get disabled publication notification users: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, fmt.Errorf("scan disabled user id: %w", err)
		}
		out[uid] = true
	}
	return out, rows.Err()
}

func (r *PostgresRepo) DeleteByPublicationID(ctx context.Context, pubID string) error {
	if _, err := r.pool.Exec(ctx, `
		DELETE FROM notifications
		WHERE entity_id = $1 AND type IN ('new_publication', 'publication_favorited')`,
		pubID,
	); err != nil {
		return fmt.Errorf("delete notifications by publication: %w", err)
	}
	return nil
}

func (r *PostgresRepo) DeleteByUserID(ctx context.Context, userID string) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete user notifications tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `DELETE FROM notifications WHERE recipient_id = $1 OR actor_id = $1`, userID); err != nil {
		return fmt.Errorf("delete user notifications: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM notification_preferences WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("delete user notification preferences: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit delete user notifications tx: %w", err)
	}
	return nil
}
