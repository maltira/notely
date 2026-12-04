CREATE TABLE IF NOT EXISTS subscriptions (
    user_id UUID NOT NULL,
    target_id UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, target_id),
    CHECK (user_id <> target_id)
);

CREATE INDEX IF NOT EXISTS idx_subscriptions_user_created ON subscriptions(user_id, created_at DESC, target_id ASC);
CREATE INDEX IF NOT EXISTS idx_subscriptions_target_created ON subscriptions(target_id, created_at DESC, user_id ASC);
CREATE INDEX IF NOT EXISTS idx_subscriptions_target_user ON subscriptions(target_id, user_id ASC);
