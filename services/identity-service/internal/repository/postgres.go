package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/maltira/notely/services/identity-service/internal/domain"
)

var (
	ErrNotFound      = errors.New("record not found")
	ErrAlreadyExists = errors.New("record already exists")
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

const selectUserFields = `
	id, name, description, avatar_url, avatar_media_id, email, password_hash,
	role, is_block, two_factor_method, totp_secret_enc, last_visit_at, created_at, updated_at`

func scanUser(row pgx.Row) (*domain.User, error) {
	var u domain.User
	err := row.Scan(
		&u.ID, &u.Name, &u.Description, &u.AvatarURL, &u.AvatarMediaID, &u.Email, &u.PasswordHash,
		&u.Role, &u.IsBlock, &u.TwoFactorMethod, &u.TOTPSecretEnc, &u.LastVisitAt, &u.CreatedAt, &u.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (r *PostgresRepo) CreateUser(ctx context.Context, name, email, passwordHash, role string) (*domain.User, error) {
	q := `
		INSERT INTO users (name, email, password_hash, role)
		VALUES ($1, lower($2), $3, $4)
		RETURNING ` + selectUserFields
	u, err := scanUser(r.pool.QueryRow(ctx, q, name, email, passwordHash, role))
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrAlreadyExists
		}
		return nil, fmt.Errorf("insert user: %w", err)
	}
	return u, nil
}

func (r *PostgresRepo) GetUserByID(ctx context.Context, id string) (*domain.User, error) {
	q := `SELECT ` + selectUserFields + ` FROM users WHERE id = $1`
	u, err := scanUser(r.pool.QueryRow(ctx, q, id))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get user by id: %w", err)
	}
	return u, nil
}

func (r *PostgresRepo) GetUserByEmail(ctx context.Context, email string) (*domain.User, error) {
	// колонка email имеет CHECK (email = lower(email)), поэтому email = lower($1) использует b-tree индекс
	q := `SELECT ` + selectUserFields + ` FROM users WHERE email = lower($1)`
	u, err := scanUser(r.pool.QueryRow(ctx, q, email))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get user by email: %w", err)
	}
	return u, nil
}

// UpdateProfile атомарно обновляет только поля профиля, не затрагивая is_block, пароль или 2FA.
func (r *PostgresRepo) UpdateProfile(ctx context.Context, userID string, patch domain.ProfilePatch) (*domain.User, *string, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("begin update profile tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var curName string
	var curDesc, curAvatarURL, curMediaID *string
	err = tx.QueryRow(ctx, `
		SELECT name, description, avatar_url, avatar_media_id
		FROM users
		WHERE id = $1
		FOR UPDATE`, userID,
	).Scan(&curName, &curDesc, &curAvatarURL, &curMediaID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("lock user for profile update: %w", err)
	}

	var prevMediaID *string
	if patch.Name != nil {
		curName = *patch.Name
	}
	if patch.SetDesc {
		curDesc = patch.Description
	}
	if patch.SetAvatar {
		if curMediaID != nil && (patch.AvatarMediaID == nil || *curMediaID != *patch.AvatarMediaID) {
			prev := *curMediaID
			prevMediaID = &prev
		}
		curAvatarURL = patch.AvatarURL
		curMediaID = patch.AvatarMediaID
	}

	updated, err := scanUser(tx.QueryRow(ctx, `
		UPDATE users
		SET name = $2,
		    description = $3,
		    avatar_url = $4,
		    avatar_media_id = $5,
		    updated_at = now()
		WHERE id = $1
		RETURNING `+selectUserFields, userID, curName, curDesc, curAvatarURL, curMediaID,
	))
	if err != nil {
		return nil, nil, fmt.Errorf("update profile fields: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, fmt.Errorf("commit update profile tx: %w", err)
	}
	return updated, prevMediaID, nil
}

// UpdateEmail обновляет только email пользователя и возвращает актуальную запись.
func (r *PostgresRepo) UpdateEmail(ctx context.Context, userID, email string) (*domain.User, error) {
	u, err := scanUser(r.pool.QueryRow(ctx, `
		UPDATE users
		SET email = lower($2), updated_at = now()
		WHERE id = $1
		RETURNING `+selectUserFields, userID, email,
	))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		if isUniqueViolation(err) {
			return nil, ErrAlreadyExists
		}
		return nil, fmt.Errorf("update email: %w", err)
	}
	return u, nil
}

// UpdatePasswordAndRevokeSessions атомарно обновляет password_hash и отзывает сессии (кроме keepSessionID, если задан).
func (r *PostgresRepo) UpdatePasswordAndRevokeSessions(ctx context.Context, userID, passwordHash, keepSessionID string) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin update password tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE users
		SET password_hash = $2, updated_at = now()
		WHERE id = $1`, userID, passwordHash,
	)
	if err != nil {
		return fmt.Errorf("update password hash: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}

	if keepSessionID != "" {
		if _, err := tx.Exec(ctx, `
			UPDATE user_sessions
			SET revoked_at = now()
			WHERE user_id = $1 AND id <> $2 AND revoked_at IS NULL`,
			userID, keepSessionID,
		); err != nil {
			return fmt.Errorf("revoke other sessions on password update: %w", err)
		}
	} else {
		if _, err := tx.Exec(ctx, `
			UPDATE user_sessions
			SET revoked_at = now()
			WHERE user_id = $1 AND revoked_at IS NULL`,
			userID,
		); err != nil {
			return fmt.Errorf("revoke all sessions on password update: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit update password tx: %w", err)
	}
	return nil
}

// UpdateTwoFactor обновляет только метод 2FA и зашифрованный TOTP-секрет.
func (r *PostgresRepo) UpdateTwoFactor(ctx context.Context, userID, method string, totpSecretEnc *string) error {
	tag, err := r.pool.Exec(ctx, `
		UPDATE users
		SET two_factor_method = $2, totp_secret_enc = $3, updated_at = now()
		WHERE id = $1`, userID, method, totpSecretEnc,
	)
	if err != nil {
		return fmt.Errorf("update two factor: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// AdminUpdateUser атомарно обновляет админские поля и при блокировке отзывает все активные сессии в той же транзакции.
func (r *PostgresRepo) AdminUpdateUser(ctx context.Context, userID string, patch domain.AdminUserPatch) (*domain.User, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin admin update tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var curName, curEmail, curRole string
	var curDesc *string
	var curIsBlock bool
	err = tx.QueryRow(ctx, `
		SELECT name, email, description, role, is_block
		FROM users
		WHERE id = $1
		FOR UPDATE`, userID,
	).Scan(&curName, &curEmail, &curDesc, &curRole, &curIsBlock)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock user for admin update: %w", err)
	}

	if patch.Name != nil {
		curName = *patch.Name
	}
	if patch.Email != nil {
		curEmail = *patch.Email
	}
	if patch.SetDesc {
		curDesc = patch.Description
	}
	if patch.Role != nil {
		curRole = *patch.Role
	}
	if patch.IsBlock != nil {
		curIsBlock = *patch.IsBlock
	}

	updated, err := scanUser(tx.QueryRow(ctx, `
		UPDATE users
		SET name = $2,
		    email = lower($3),
		    description = $4,
		    role = $5,
		    is_block = $6,
		    updated_at = now()
		WHERE id = $1
		RETURNING `+selectUserFields, userID, curName, curEmail, curDesc, curRole, curIsBlock,
	))
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrAlreadyExists
		}
		return nil, fmt.Errorf("admin update user: %w", err)
	}

	if patch.IsBlock != nil && *patch.IsBlock {
		if _, err := tx.Exec(ctx, `
			UPDATE user_sessions
			SET revoked_at = now()
			WHERE user_id = $1 AND revoked_at IS NULL`,
			userID,
		); err != nil {
			return nil, fmt.Errorf("revoke sessions on block: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit admin update tx: %w", err)
	}
	return updated, nil
}

func (r *PostgresRepo) UpdateLastVisit(ctx context.Context, userID string, at time.Time) error {
	_, err := r.pool.Exec(ctx, `UPDATE users SET last_visit_at = $2 WHERE id = $1`, userID, at)
	return err
}

func (r *PostgresRepo) DeleteUser(ctx context.Context, id string) error {
	tag, err := r.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *PostgresRepo) ListUsers(ctx context.Context, f domain.ListUsersFilter) ([]domain.User, int64, error) {
	if f.Page < 1 {
		f.Page = 1
	}
	if f.Limit < 1 || f.Limit > 100 {
		f.Limit = 20
	}

	var args []any
	where := ""
	if s := strings.TrimSpace(f.Search); s != "" {
		escaped := escapeLike(strings.ToLower(s))
		args = append(args, "%"+escaped+"%")
		if f.SearchEmail {
			where = ` WHERE lower(name) LIKE $1 ESCAPE '\' OR email LIKE $1 ESCAPE '\'`
		} else {
			where = ` WHERE lower(name) LIKE $1 ESCAPE '\'`
		}
	}

	var total int64
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM users`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count users: %w", err)
	}

	orderCol := "created_at"
	switch f.SortBy {
	case "name":
		orderCol = "name"
	case "created_at":
		orderCol = "created_at"
	case "email":
		if f.SearchEmail {
			orderCol = "email"
		}
	case "role":
		if f.SearchEmail {
			orderCol = "role"
		}
	case "status":
		if f.SearchEmail {
			orderCol = "is_block"
		}
	case "last_visit":
		if f.SearchEmail {
			orderCol = "last_visit_at"
		}
	case "id":
		if f.SearchEmail {
			orderCol = "id"
		}
	}
	dir := "ASC"
	if f.SortDesc {
		dir = "DESC"
	}

	offset := (f.Page - 1) * f.Limit
	args = append(args, f.Limit, offset)
	limitIdx := len(args) - 1
	offsetIdx := len(args)

	orderClause := fmt.Sprintf("%s %s", orderCol, dir)
	if orderCol != "id" {
		orderClause += ", id ASC"
	}

	q := fmt.Sprintf(
		`SELECT %s FROM users%s ORDER BY %s LIMIT $%d OFFSET $%d`,
		selectUserFields, where, orderClause, limitIdx, offsetIdx,
	)

	rows, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	var users []domain.User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan listed user: %w", err)
		}
		users = append(users, *u)
	}
	return users, total, rows.Err()
}

func (r *PostgresRepo) GetUsersByIDs(ctx context.Context, ids []string) (map[string]domain.UserSummary, error) {
	result := make(map[string]domain.UserSummary, len(ids))
	if len(ids) == 0 {
		return result, nil
	}

	rows, err := r.pool.Query(ctx, `
		SELECT id, name, description, avatar_url, role, is_block
		FROM users
		WHERE id = ANY($1::uuid[])`, ids,
	)
	if err != nil {
		return nil, fmt.Errorf("get users by ids: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var s domain.UserSummary
		if err := rows.Scan(&s.ID, &s.Name, &s.Description, &s.AvatarURL, &s.Role, &s.IsBlock); err != nil {
			return nil, fmt.Errorf("scan user summary: %w", err)
		}
		result[s.ID] = s
	}
	return result, rows.Err()
}

func (r *PostgresRepo) CheckUserAccess(ctx context.Context, userID, sessionID string) (*domain.UserAccess, error) {
	var a domain.UserAccess
	if sessionID != "" {
		err := r.pool.QueryRow(ctx, `
			SELECT u.is_block, u.role,
			       EXISTS (
			           SELECT 1 FROM user_sessions s
			           WHERE s.id = $2
			             AND s.user_id = u.id
			             AND s.revoked_at IS NULL
			             AND s.expires_at > now()
			       )
			FROM users u
			WHERE u.id = $1`, userID, sessionID,
		).Scan(&a.IsBlock, &a.Role, &a.SessionActive)
		if errors.Is(err, pgx.ErrNoRows) {
			return &domain.UserAccess{Exists: false}, nil
		}
		if err != nil {
			return nil, fmt.Errorf("check user access with session: %w", err)
		}
		a.Exists = true
		return &a, nil
	}

	err := r.pool.QueryRow(ctx, `
		SELECT is_block, role
		FROM users
		WHERE id = $1`, userID,
	).Scan(&a.IsBlock, &a.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return &domain.UserAccess{Exists: false}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("check user access: %w", err)
	}
	a.Exists = true
	a.SessionActive = true
	return &a, nil
}

func (r *PostgresRepo) CreateSession(ctx context.Context, s *domain.Session) (*domain.Session, error) {
	const q = `
		INSERT INTO user_sessions (user_id, refresh_token_hash, ip, user_agent, device_name, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, last_used_at, created_at`
	err := r.pool.QueryRow(ctx, q, s.UserID, s.RefreshTokenHash, s.IP, s.UserAgent, s.DeviceName, s.ExpiresAt).
		Scan(&s.ID, &s.LastUsedAt, &s.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}
	return s, nil
}

func (r *PostgresRepo) GetSessionByRefreshHash(ctx context.Context, hash string) (*domain.Session, error) {
	const q = `
		SELECT id, user_id, refresh_token_hash, ip, user_agent, device_name, last_used_at, expires_at, revoked_at, created_at
		FROM user_sessions
		WHERE refresh_token_hash = $1`
	var s domain.Session
	err := r.pool.QueryRow(ctx, q, hash).Scan(
		&s.ID, &s.UserID, &s.RefreshTokenHash, &s.IP, &s.UserAgent, &s.DeviceName,
		&s.LastUsedAt, &s.ExpiresAt, &s.RevokedAt, &s.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get session by hash: %w", err)
	}
	return &s, nil
}

// RotateSession выполняет CAS-ротацию: обновляет только если совпадает старый хэш и сессия активна.
func (r *PostgresRepo) RotateSession(ctx context.Context, sessionID, expectedOldHash, newHash, ip, ua, device string, newExpiresAt time.Time) error {
	tag, err := r.pool.Exec(ctx, `
		UPDATE user_sessions
		SET refresh_token_hash = $3,
		    ip = $4,
		    user_agent = $5,
		    device_name = $6,
		    last_used_at = now(),
		    expires_at = $7
		WHERE id = $1
		  AND refresh_token_hash = $2
		  AND revoked_at IS NULL
		  AND expires_at > now()`,
		sessionID, expectedOldHash, newHash, ip, ua, device, newExpiresAt,
	)
	if err != nil {
		return fmt.Errorf("rotate session: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *PostgresRepo) ListActiveSessions(ctx context.Context, userID string) ([]domain.Session, error) {
	const q = `
		SELECT id, user_id, refresh_token_hash, ip, user_agent, device_name, last_used_at, expires_at, revoked_at, created_at
		FROM user_sessions
		WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > now()
		ORDER BY last_used_at DESC`
	rows, err := r.pool.Query(ctx, q, userID)
	if err != nil {
		return nil, fmt.Errorf("list active sessions: %w", err)
	}
	defer rows.Close()

	var sessions []domain.Session
	for rows.Next() {
		var s domain.Session
		if err := rows.Scan(
			&s.ID, &s.UserID, &s.RefreshTokenHash, &s.IP, &s.UserAgent, &s.DeviceName,
			&s.LastUsedAt, &s.ExpiresAt, &s.RevokedAt, &s.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan session: %w", err)
		}
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}

func (r *PostgresRepo) RevokeSession(ctx context.Context, userID, sessionID string) error {
	tag, err := r.pool.Exec(ctx, `
		UPDATE user_sessions
		SET revoked_at = now()
		WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL`,
		sessionID, userID,
	)
	if err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *PostgresRepo) RevokeOtherSessions(ctx context.Context, userID, keepSessionID string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE user_sessions
		SET revoked_at = now()
		WHERE user_id = $1 AND id <> $2 AND revoked_at IS NULL`,
		userID, keepSessionID,
	)
	if err != nil {
		return fmt.Errorf("revoke other sessions: %w", err)
	}
	return nil
}

func (r *PostgresRepo) RevokeAllSessions(ctx context.Context, userID string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE user_sessions
		SET revoked_at = now()
		WHERE user_id = $1 AND revoked_at IS NULL`,
		userID,
	)
	if err != nil {
		return fmt.Errorf("revoke all sessions: %w", err)
	}
	return nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}
