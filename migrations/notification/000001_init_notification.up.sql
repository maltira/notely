CREATE TABLE IF NOT EXISTS notifications (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    event_id UUID NOT NULL,
    recipient_id UUID NOT NULL,
    actor_id UUID NOT NULL,
    type TEXT NOT NULL CHECK (type IN ('new_subscriber', 'new_publication', 'publication_favorited')),
    entity_id UUID NOT NULL,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    is_read BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (event_id, recipient_id)
);

CREATE INDEX IF NOT EXISTS idx_notifications_recipient_created
    ON notifications(recipient_id, created_at DESC, id ASC);
CREATE INDEX IF NOT EXISTS idx_notifications_recipient_unread
    ON notifications(recipient_id, created_at DESC, id ASC) WHERE is_read = false;
CREATE INDEX IF NOT EXISTS idx_notifications_actor_id
    ON notifications(actor_id);
CREATE INDEX IF NOT EXISTS idx_notifications_entity_id
    ON notifications(entity_id);

CREATE TABLE IF NOT EXISTS notification_preferences (
    user_id UUID PRIMARY KEY,
    on_new_subscriber BOOLEAN NOT NULL DEFAULT true,
    on_new_publication BOOLEAN NOT NULL DEFAULT true,
    on_publication_favorited BOOLEAN NOT NULL DEFAULT true,
    sound_enabled BOOLEAN NOT NULL DEFAULT true,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
