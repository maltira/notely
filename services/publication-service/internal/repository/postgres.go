package repository

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/maltira/notely/services/publication-service/internal/domain"
)

var (
	ErrNotFound      = errors.New("record not found")
	ErrForbidden     = errors.New("forbidden")
	ErrDraftFavorite = errors.New("cannot favorite a draft publication")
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

const selectPubFields = `id, user_id, title, content, plain_text, is_draft, favorites_count, media_ids, created_at, updated_at`

func scanPub(row pgx.Row) (*domain.Publication, error) {
	var p domain.Publication
	var mediaIDs []string
	err := row.Scan(
		&p.ID, &p.UserID, &p.Title, &p.ContentJSON, &p.PlainText,
		&p.IsDraft, &p.FavoritesCount, &mediaIDs, &p.CreatedAt, &p.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.MediaIDs = mediaIDs
	return &p, nil
}

func (r *PostgresRepo) CreatePublication(ctx context.Context, p *domain.Publication, categoryNames []string) (*domain.Publication, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create publication tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	media := p.MediaIDs
	if media == nil {
		media = []string{}
	}

	created, err := scanPub(tx.QueryRow(ctx, `
		INSERT INTO publications (user_id, title, content, plain_text, is_draft, media_ids)
		VALUES ($1, $2, $3::jsonb, $4, $5, $6::uuid[])
		RETURNING `+selectPubFields,
		p.UserID, p.Title, string(p.ContentJSON), p.PlainText, p.IsDraft, media,
	))
	if err != nil {
		return nil, fmt.Errorf("insert publication: %w", err)
	}

	cats, err := replacePubCategoriesTx(ctx, tx, created.ID, categoryNames)
	if err != nil {
		return nil, err
	}
	created.Categories = cats

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create publication tx: %w", err)
	}
	return created, nil
}

type UpdateResult struct {
	Publication      *domain.Publication
	PublishedNow     bool
	DetachedMediaIDs []string
}

func (r *PostgresRepo) UpdatePublication(ctx context.Context, id, actorID string, isAdmin bool, patch domain.UpdatePatch) (*UpdateResult, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update publication tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var curUserID, curTitle, curPlain string
	var curContent []byte
	var curDraft bool
	var curMedia []string
	err = tx.QueryRow(ctx, `
		SELECT user_id, title, content, plain_text, is_draft, media_ids
		FROM publications
		WHERE id = $1
		FOR UPDATE`, id,
	).Scan(&curUserID, &curTitle, &curContent, &curPlain, &curDraft, &curMedia)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock publication: %w", err)
	}
	if curUserID != actorID && !isAdmin {
		if curDraft {
			return nil, ErrNotFound
		}
		return nil, ErrForbidden
	}

	wasDraft := curDraft
	if patch.Title != nil {
		curTitle = *patch.Title
	}
	if patch.ContentJSON != nil {
		curContent = patch.ContentJSON
	}
	if patch.PlainText != nil {
		curPlain = *patch.PlainText
	}
	if patch.IsDraft != nil {
		curDraft = *patch.IsDraft
	}

	var detached []string
	if patch.ReplaceMedia {
		newSet := make(map[string]struct{}, len(patch.MediaIDs))
		for _, mid := range patch.MediaIDs {
			newSet[mid] = struct{}{}
		}
		for _, oldID := range curMedia {
			if _, keep := newSet[oldID]; !keep {
				detached = append(detached, oldID)
			}
		}
		curMedia = patch.MediaIDs
	}
	if curMedia == nil {
		curMedia = []string{}
	}

	if patch.Validate != nil {
		candidate := domain.Publication{
			ID:          id,
			UserID:      curUserID,
			Title:       curTitle,
			ContentJSON: curContent,
			PlainText:   curPlain,
			IsDraft:     curDraft,
			MediaIDs:    curMedia,
		}
		if err := patch.Validate(wasDraft, candidate); err != nil {
			return nil, err
		}
	}

	updated, err := scanPub(tx.QueryRow(ctx, `
		UPDATE publications
		SET title = $2,
		    content = $3::jsonb,
		    plain_text = $4,
		    is_draft = $5,
		    media_ids = $6::uuid[],
		    updated_at = now()
		WHERE id = $1
		RETURNING `+selectPubFields,
		id, curTitle, string(curContent), curPlain, curDraft, curMedia,
	))
	if err != nil {
		return nil, fmt.Errorf("update publication: %w", err)
	}

	if patch.ReplaceCategories {
		cats, err := replacePubCategoriesTx(ctx, tx, updated.ID, patch.Categories)
		if err != nil {
			return nil, err
		}
		updated.Categories = cats
	} else {
		cats, err := loadPubCategoriesTx(ctx, tx, updated.ID)
		if err != nil {
			return nil, err
		}
		updated.Categories = cats
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update publication tx: %w", err)
	}

	return &UpdateResult{
		Publication:      updated,
		PublishedNow:     wasDraft && !updated.IsDraft,
		DetachedMediaIDs: detached,
	}, nil
}

type DeletedPublication struct {
	ID       string
	AuthorID string
	MediaIDs []string
}

func (r *PostgresRepo) DeletePublication(ctx context.Context, id, actorID string, isAdmin bool) (*DeletedPublication, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin delete publication tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var authorID string
	var isDraft bool
	var mediaIDs []string
	err = tx.QueryRow(ctx, `
		SELECT user_id, is_draft, media_ids
		FROM publications
		WHERE id = $1
		FOR UPDATE`, id,
	).Scan(&authorID, &isDraft, &mediaIDs)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock publication for delete: %w", err)
	}
	if authorID != actorID && !isAdmin {
		if isDraft {
			return nil, ErrNotFound
		}
		return nil, ErrForbidden
	}

	if _, err := tx.Exec(ctx, `DELETE FROM publications WHERE id = $1`, id); err != nil {
		return nil, fmt.Errorf("delete publication: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit delete publication tx: %w", err)
	}
	return &DeletedPublication{ID: id, AuthorID: authorID, MediaIDs: mediaIDs}, nil
}

func (r *PostgresRepo) GetPublicationByID(ctx context.Context, id string) (*domain.Publication, error) {
	p, err := scanPub(r.pool.QueryRow(ctx, `SELECT `+selectPubFields+` FROM publications WHERE id = $1`, id))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get publication by id: %w", err)
	}
	pubs := []domain.Publication{*p}
	if err := r.attachCategories(ctx, pubs); err != nil {
		return nil, err
	}
	return &pubs[0], nil
}

func (r *PostgresRepo) ListPublications(ctx context.Context, f domain.ListFilter) ([]domain.Publication, int64, error) {
	conds := []string{"p.is_draft = false"}
	var args []any

	if s := strings.TrimSpace(f.Search); s != "" {
		args = append(args, "%"+escapeLike(strings.ToLower(s))+"%")
		idx := len(args)
		conds = append(conds, fmt.Sprintf(`(lower(p.title) LIKE $%d ESCAPE '\' OR lower(p.plain_text) LIKE $%d ESCAPE '\')`, idx, idx))
	}
	if f.CategoryID != "" {
		args = append(args, f.CategoryID)
		conds = append(conds, fmt.Sprintf(`EXISTS (SELECT 1 FROM publication_categories pc WHERE pc.publication_id = p.id AND pc.category_id = $%d)`, len(args)))
	}
	if cn := strings.TrimSpace(f.CategoryName); cn != "" {
		args = append(args, strings.ToLower(cn))
		conds = append(conds, fmt.Sprintf(`EXISTS (SELECT 1 FROM publication_categories pc JOIN categories c ON c.id = pc.category_id WHERE pc.publication_id = p.id AND c.name_lower = $%d)`, len(args)))
	}

	where := " WHERE " + strings.Join(conds, " AND ")
	return r.listWithWhere(ctx, where, args, f.Page, f.Limit)
}

func (r *PostgresRepo) ListPublicationsByAuthors(ctx context.Context, authorIDs []string, page, limit int, search string) ([]domain.Publication, int64, error) {
	if len(authorIDs) == 0 {
		return []domain.Publication{}, 0, nil
	}
	args := []any{authorIDs}
	conds := []string{"p.is_draft = false", "p.user_id = ANY($1::uuid[])"}
	if s := strings.TrimSpace(search); s != "" {
		args = append(args, "%"+escapeLike(strings.ToLower(s))+"%")
		idx := len(args)
		conds = append(conds, fmt.Sprintf(`(lower(p.title) LIKE $%d ESCAPE '\' OR lower(p.plain_text) LIKE $%d ESCAPE '\')`, idx, idx))
	}
	where := " WHERE " + strings.Join(conds, " AND ")
	return r.listWithWhere(ctx, where, args, page, limit)
}

func (r *PostgresRepo) ListPublicationsByUser(ctx context.Context, userID string, isDraft bool, page, limit int, search string) ([]domain.Publication, int64, error) {
	args := []any{userID, isDraft}
	conds := []string{"p.user_id = $1", "p.is_draft = $2"}
	if s := strings.TrimSpace(search); s != "" {
		args = append(args, "%"+escapeLike(strings.ToLower(s))+"%")
		idx := len(args)
		conds = append(conds, fmt.Sprintf(`(lower(p.title) LIKE $%d ESCAPE '\' OR lower(p.plain_text) LIKE $%d ESCAPE '\')`, idx, idx))
	}
	where := " WHERE " + strings.Join(conds, " AND ")
	return r.listWithWhere(ctx, where, args, page, limit)
}

func (r *PostgresRepo) listWithWhere(ctx context.Context, where string, args []any, page, limit int) ([]domain.Publication, int64, error) {
	var total int64
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM publications p`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count publications: %w", err)
	}
	if total == 0 {
		return []domain.Publication{}, 0, nil
	}

	offset := (page - 1) * limit
	args = append(args, limit, offset)
	limitIdx := len(args) - 1
	offsetIdx := len(args)

	q := fmt.Sprintf(`
		SELECT p.id, p.user_id, p.title, p.content, p.plain_text, p.is_draft, p.favorites_count, p.media_ids, p.created_at, p.updated_at
		FROM publications p%s
		ORDER BY p.created_at DESC, p.id ASC
		LIMIT $%d OFFSET $%d`,
		where, limitIdx, offsetIdx,
	)

	rows, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list publications: %w", err)
	}
	defer rows.Close()

	var pubs []domain.Publication
	for rows.Next() {
		p, err := scanPub(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan publication: %w", err)
		}
		pubs = append(pubs, *p)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if err := r.attachCategories(ctx, pubs); err != nil {
		return nil, 0, err
	}
	return pubs, total, nil
}

func (r *PostgresRepo) ListCategories(ctx context.Context, search string) ([]domain.Category, error) {
	var args []any
	searchCond := ""
	if s := strings.TrimSpace(search); s != "" {
		args = append(args, "%"+escapeLike(strings.ToLower(s))+"%")
		searchCond = ` AND c.name_lower LIKE $1 ESCAPE '\'`
	}

	q := `
		SELECT c.id, c.name, count(pc.publication_id) AS pub_count
		FROM categories c
		JOIN publication_categories pc ON pc.category_id = c.id
		JOIN publications p ON p.id = pc.publication_id AND p.is_draft = false
		WHERE 1=1` + searchCond + `
		GROUP BY c.id, c.name
		ORDER BY c.name_lower ASC, c.id ASC`

	rows, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list categories: %w", err)
	}
	defer rows.Close()

	var cats []domain.Category
	for rows.Next() {
		var c domain.Category
		if err := rows.Scan(&c.ID, &c.Name, &c.PublicationsCount); err != nil {
			return nil, fmt.Errorf("scan category: %w", err)
		}
		cats = append(cats, c)
	}
	return cats, rows.Err()
}

type FavoriteResult struct {
	IsFavorite     bool
	FavoritesCount int64
	Changed        bool
	AuthorID       string
	Title          string
}

func (r *PostgresRepo) SetFavorite(ctx context.Context, userID, pubID string, isFavorite bool) (*FavoriteResult, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin set favorite tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var authorID, title string
	var isDraft bool
	var favCount int64
	err = tx.QueryRow(ctx, `
		SELECT user_id, title, is_draft, favorites_count
		FROM publications
		WHERE id = $1
		FOR UPDATE`, pubID,
	).Scan(&authorID, &title, &isDraft, &favCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock publication for favorite: %w", err)
	}
	if isDraft {
		if authorID != userID {
			return nil, ErrNotFound
		}
		return nil, ErrDraftFavorite
	}

	changed := false
	if isFavorite {
		tag, err := tx.Exec(ctx, `
			INSERT INTO favorite_publications (user_id, publication_id)
			VALUES ($1, $2)
			ON CONFLICT (user_id, publication_id) DO NOTHING`,
			userID, pubID,
		)
		if err != nil {
			return nil, fmt.Errorf("insert favorite: %w", err)
		}
		if tag.RowsAffected() > 0 {
			changed = true
			if err := tx.QueryRow(ctx, `
				UPDATE publications
				SET favorites_count = favorites_count + 1
				WHERE id = $1
				RETURNING favorites_count`, pubID,
			).Scan(&favCount); err != nil {
				return nil, fmt.Errorf("increment favorites_count: %w", err)
			}
		}
	} else {
		tag, err := tx.Exec(ctx, `
			DELETE FROM favorite_publications
			WHERE user_id = $1 AND publication_id = $2`,
			userID, pubID,
		)
		if err != nil {
			return nil, fmt.Errorf("delete favorite: %w", err)
		}
		if tag.RowsAffected() > 0 {
			changed = true
			if err := tx.QueryRow(ctx, `
				UPDATE publications
				SET favorites_count = GREATEST(0, favorites_count - 1)
				WHERE id = $1
				RETURNING favorites_count`, pubID,
			).Scan(&favCount); err != nil {
				return nil, fmt.Errorf("decrement favorites_count: %w", err)
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit set favorite tx: %w", err)
	}
	return &FavoriteResult{
		IsFavorite:     isFavorite,
		FavoritesCount: favCount,
		Changed:        changed,
		AuthorID:       authorID,
		Title:          title,
	}, nil
}

func (r *PostgresRepo) CheckFavoritesBatch(ctx context.Context, userID string, pubIDs []string) (map[string]bool, error) {
	out := make(map[string]bool, len(pubIDs))
	if len(pubIDs) == 0 {
		return out, nil
	}
	for _, id := range pubIDs {
		out[id] = false
	}

	rows, err := r.pool.Query(ctx, `
		SELECT publication_id
		FROM favorite_publications
		WHERE user_id = $1 AND publication_id = ANY($2::uuid[])`,
		userID, pubIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("check favorites batch: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var pid string
		if err := rows.Scan(&pid); err != nil {
			return nil, fmt.Errorf("scan favorite pub id: %w", err)
		}
		out[pid] = true
	}
	return out, rows.Err()
}

func (r *PostgresRepo) ListFavorites(ctx context.Context, userID string, page, limit int, search string) ([]domain.Publication, int64, error) {
	args := []any{userID}
	searchCond := ""
	if s := strings.TrimSpace(search); s != "" {
		args = append(args, "%"+escapeLike(strings.ToLower(s))+"%")
		searchCond = ` AND (lower(p.title) LIKE $2 ESCAPE '\' OR lower(p.plain_text) LIKE $2 ESCAPE '\')`
	}

	var total int64
	if err := r.pool.QueryRow(ctx, `
		SELECT count(*)
		FROM favorite_publications f
		JOIN publications p ON p.id = f.publication_id
		WHERE f.user_id = $1 AND p.is_draft = false`+searchCond, args...,
	).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count favorites: %w", err)
	}
	if total == 0 {
		return []domain.Publication{}, 0, nil
	}

	offset := (page - 1) * limit
	args = append(args, limit, offset)
	limitIdx := len(args) - 1
	offsetIdx := len(args)

	q := fmt.Sprintf(`
		SELECT p.id, p.user_id, p.title, p.content, p.plain_text, p.is_draft, p.favorites_count, p.media_ids, p.created_at, p.updated_at
		FROM favorite_publications f
		JOIN publications p ON p.id = f.publication_id
		WHERE f.user_id = $1 AND p.is_draft = false%s
		ORDER BY f.created_at DESC, f.publication_id ASC
		LIMIT $%d OFFSET $%d`,
		searchCond, limitIdx, offsetIdx,
	)

	rows, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list favorites: %w", err)
	}
	defer rows.Close()

	var pubs []domain.Publication
	for rows.Next() {
		p, err := scanPub(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan favorite publication: %w", err)
		}
		pubs = append(pubs, *p)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if err := r.attachCategories(ctx, pubs); err != nil {
		return nil, 0, err
	}
	return pubs, total, nil
}

// DeleteByUserID удаляет избранное (с корректировкой favorites_count) и все публикации пользователя.
func (r *PostgresRepo) DeleteByUserID(ctx context.Context, userID string) ([]DeletedPublication, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin delete user publications tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		WITH deleted_favs AS (
			DELETE FROM favorite_publications
			WHERE user_id = $1
			RETURNING publication_id
		)
		UPDATE publications p
		SET favorites_count = GREATEST(0, p.favorites_count - 1)
		FROM deleted_favs d
		WHERE p.id = d.publication_id`,
		userID,
	); err != nil {
		return nil, fmt.Errorf("delete user favorites and decrement counters: %w", err)
	}

	rows, err := tx.Query(ctx, `
		DELETE FROM publications
		WHERE user_id = $1
		RETURNING id, user_id, media_ids`, userID,
	)
	if err != nil {
		return nil, fmt.Errorf("delete user publications: %w", err)
	}
	var deleted []DeletedPublication
	for rows.Next() {
		var d DeletedPublication
		if err := rows.Scan(&d.ID, &d.AuthorID, &d.MediaIDs); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan deleted publication: %w", err)
		}
		deleted = append(deleted, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit delete user publications tx: %w", err)
	}
	return deleted, nil
}

func replacePubCategoriesTx(ctx context.Context, tx pgx.Tx, pubID string, names []string) ([]domain.PublicationCategory, error) {
	if _, err := tx.Exec(ctx, `DELETE FROM publication_categories WHERE publication_id = $1`, pubID); err != nil {
		return nil, fmt.Errorf("clear publication categories: %w", err)
	}
	if len(names) == 0 {
		return []domain.PublicationCategory{}, nil
	}

	// сортируем вставляемые имена по name_lower и используем DO NOTHING, чтобы исключить row-lock deadlock
	sortedNames := make([]string, len(names))
	copy(sortedNames, names)
	sort.Slice(sortedNames, func(i, j int) bool {
		return strings.ToLower(sortedNames[i]) < strings.ToLower(sortedNames[j])
	})

	if _, err := tx.Exec(ctx, `
		INSERT INTO categories (name)
		SELECT unnest($1::text[])
		ON CONFLICT (name_lower) DO NOTHING`,
		sortedNames,
	); err != nil {
		return nil, fmt.Errorf("insert categories: %w", err)
	}

	lowers := make([]string, len(names))
	for i, name := range names {
		lowers[i] = strings.ToLower(name)
	}

	rows, err := tx.Query(ctx, `
		SELECT id, name, name_lower
		FROM categories
		WHERE name_lower = ANY($1::text[])`,
		lowers,
	)
	if err != nil {
		return nil, fmt.Errorf("select categories: %w", err)
	}
	byLower := make(map[string]struct {
		id   string
		name string
	}, len(names))
	for rows.Next() {
		var id, name, lower string
		if err := rows.Scan(&id, &name, &lower); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan category: %w", err)
		}
		byLower[lower] = struct {
			id   string
			name string
		}{id: id, name: name}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]domain.PublicationCategory, 0, len(names))
	for i, name := range names {
		cat, ok := byLower[strings.ToLower(name)]
		if !ok {
			return nil, fmt.Errorf("category %q not found after insert", name)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO publication_categories (publication_id, category_id, display_order)
			VALUES ($1, $2, $3)
			ON CONFLICT (publication_id, category_id) DO NOTHING`,
			pubID, cat.id, i,
		); err != nil {
			return nil, fmt.Errorf("link publication category: %w", err)
		}
		out = append(out, domain.PublicationCategory{
			CategoryID:   cat.id,
			Name:         cat.name,
			DisplayOrder: int32(i),
		})
	}
	return out, nil
}

func loadPubCategoriesTx(ctx context.Context, tx pgx.Tx, pubID string) ([]domain.PublicationCategory, error) {
	rows, err := tx.Query(ctx, `
		SELECT c.id, c.name, pc.display_order
		FROM publication_categories pc
		JOIN categories c ON c.id = pc.category_id
		WHERE pc.publication_id = $1
		ORDER BY pc.display_order ASC`, pubID,
	)
	if err != nil {
		return nil, fmt.Errorf("load publication categories: %w", err)
	}
	defer rows.Close()

	var cats []domain.PublicationCategory
	for rows.Next() {
		var pc domain.PublicationCategory
		if err := rows.Scan(&pc.CategoryID, &pc.Name, &pc.DisplayOrder); err != nil {
			return nil, fmt.Errorf("scan publication category: %w", err)
		}
		cats = append(cats, pc)
	}
	return cats, rows.Err()
}

func (r *PostgresRepo) attachCategories(ctx context.Context, pubs []domain.Publication) error {
	if len(pubs) == 0 {
		return nil
	}
	ids := make([]string, len(pubs))
	byID := make(map[string]int, len(pubs))
	for i := range pubs {
		ids[i] = pubs[i].ID
		byID[pubs[i].ID] = i
		pubs[i].Categories = []domain.PublicationCategory{}
	}

	rows, err := r.pool.Query(ctx, `
		SELECT pc.publication_id, c.id, c.name, pc.display_order
		FROM publication_categories pc
		JOIN categories c ON c.id = pc.category_id
		WHERE pc.publication_id = ANY($1::uuid[])
		ORDER BY pc.publication_id, pc.display_order ASC`, ids,
	)
	if err != nil {
		return fmt.Errorf("attach publication categories: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var pubID string
		var pc domain.PublicationCategory
		if err := rows.Scan(&pubID, &pc.CategoryID, &pc.Name, &pc.DisplayOrder); err != nil {
			return fmt.Errorf("scan attached category: %w", err)
		}
		if idx, ok := byID[pubID]; ok {
			pubs[idx].Categories = append(pubs[idx].Categories, pc)
		}
	}
	return rows.Err()
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}
