CREATE TABLE IF NOT EXISTS publications (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL,
    title TEXT NOT NULL,
    content JSONB NOT NULL DEFAULT '{"type":"doc","content":[]}'::jsonb,
    plain_text TEXT NOT NULL DEFAULT '',
    is_draft BOOLEAN NOT NULL DEFAULT false,
    favorites_count BIGINT NOT NULL DEFAULT 0 CHECK (favorites_count >= 0),
    media_ids UUID[] NOT NULL DEFAULT '{}'::uuid[],
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_publications_user_draft_created ON publications(user_id, is_draft, created_at DESC, id ASC);
CREATE INDEX IF NOT EXISTS idx_publications_published_created ON publications(created_at DESC, id ASC) WHERE is_draft = false;
CREATE INDEX IF NOT EXISTS idx_publications_title_trgm ON publications USING gin (lower(title) gin_trgm_ops);
CREATE INDEX IF NOT EXISTS idx_publications_plain_text_trgm ON publications USING gin (lower(plain_text) gin_trgm_ops);

CREATE TABLE IF NOT EXISTS categories (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL CHECK (name = btrim(name) AND name <> ''),
    name_lower TEXT GENERATED ALWAYS AS (lower(name)) STORED UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_categories_name_trgm ON categories USING gin (name_lower gin_trgm_ops);

CREATE TABLE IF NOT EXISTS publication_categories (
    publication_id UUID NOT NULL REFERENCES publications(id) ON DELETE CASCADE,
    category_id UUID NOT NULL REFERENCES categories(id) ON DELETE CASCADE,
    display_order SMALLINT NOT NULL DEFAULT 0 CHECK (display_order >= 0 AND display_order < 4),
    PRIMARY KEY (publication_id, category_id)
);

CREATE INDEX IF NOT EXISTS idx_publication_categories_category_id ON publication_categories(category_id);

CREATE TABLE IF NOT EXISTS favorite_publications (
    user_id UUID NOT NULL,
    publication_id UUID NOT NULL REFERENCES publications(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, publication_id)
);

CREATE INDEX IF NOT EXISTS idx_favorite_publications_pub_id ON favorite_publications(publication_id);
CREATE INDEX IF NOT EXISTS idx_favorite_publications_user_created ON favorite_publications(user_id, created_at DESC, publication_id ASC);
