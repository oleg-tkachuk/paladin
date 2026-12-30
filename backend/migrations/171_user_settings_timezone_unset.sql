-- +goose Up
-- +goose StatementBegin

-- An empty timezone is one the user has not chosen; the console then writes
-- times in the browser's. The default was 'UTC', written on the first save of
-- anything — a recent item, a theme — so a stored 'UTC' says nothing about
-- choice. Those rows return to unset; a user who did want UTC chooses it again.
ALTER TABLE user_settings ALTER COLUMN timezone SET DEFAULT '';
UPDATE user_settings SET timezone = '' WHERE timezone = 'UTC';

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE user_settings ALTER COLUMN timezone SET DEFAULT 'UTC';
UPDATE user_settings SET timezone = 'UTC' WHERE timezone = '';
-- +goose StatementEnd
