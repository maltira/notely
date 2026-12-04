CREATE TABLE IF NOT EXISTS media_files (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id UUID NOT NULL,
    bucket TEXT NOT NULL,
    object_key TEXT NOT NULL,
    purpose TEXT NOT NULL CHECK (purpose IN ('avatar', 'publication')),
    mime_type TEXT NOT NULL,
    size_bytes BIGINT NOT NULL CHECK (size_bytes > 0),
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'attached', 'deleting')),
    entity_id UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (bucket, object_key),
    CHECK (
        (status IN ('pending', 'deleting') AND entity_id IS NULL)
        OR (status = 'attached' AND entity_id IS NOT NULL)
    )
);

CREATE INDEX IF NOT EXISTS idx_media_files_owner_id ON media_files(owner_id);
CREATE INDEX IF NOT EXISTS idx_media_files_entity_id ON media_files(entity_id) WHERE entity_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_media_files_cleanup_created ON media_files(created_at) WHERE status IN ('pending', 'deleting');
