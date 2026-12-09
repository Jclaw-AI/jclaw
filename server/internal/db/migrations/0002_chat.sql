-- Link JClaw accounts to their chat backend identity.
-- chat_token is encrypted with JCLAW_SECRET_KEY (internal/secret).

ALTER TABLE users
    ADD COLUMN chat_user_id text,
    ADD COLUMN chat_token   text;

CREATE UNIQUE INDEX users_chat_user_id_key ON users (chat_user_id) WHERE chat_user_id IS NOT NULL;
