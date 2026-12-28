-- +goose Up
-- Emailing ebooks (docs/architecture/ebook-email.md). An access group lets its
-- members use it and limits how many books each account sends an hour; every
-- existing group starts without it.
ALTER TABLE access_groups
    ADD COLUMN ebook_email_allowed boolean NOT NULL DEFAULT false,
    ADD COLUMN ebook_emails_per_hour integer NOT NULL DEFAULT 20 CHECK (ebook_emails_per_hour BETWEEN 1 AND 1000);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION advance_access_group_configuration_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP = 'INSERT' THEN
  NEW.configuration_revision := nextval('access_group_configuration_revision_seq');
 ELSIF ROW(NEW.id,NEW.name,NEW.description,NEW.library_ids,NEW.max_playback_quality,
 NEW.download_allowed,NEW.download_transcode_allowed,NEW.transcode_allowed,NEW.audio_transcode_allowed,
 NEW.max_streams,NEW.conditional_live_streams,NEW.max_transcodes,NEW.max_remote_stream_bitrate_kbps,NEW.max_local_stream_bitrate_kbps,
 NEW.max_profiles,NEW.allowed_permissions,NEW.requests_allowed,NEW.ebook_email_allowed,NEW.ebook_emails_per_hour,NEW.is_default,NEW.created_at,NEW.updated_at)
 IS DISTINCT FROM ROW(OLD.id,OLD.name,OLD.description,OLD.library_ids,OLD.max_playback_quality,
 OLD.download_allowed,OLD.download_transcode_allowed,OLD.transcode_allowed,OLD.audio_transcode_allowed,
 OLD.max_streams,OLD.conditional_live_streams,OLD.max_transcodes,OLD.max_remote_stream_bitrate_kbps,OLD.max_local_stream_bitrate_kbps,
 OLD.max_profiles,OLD.allowed_permissions,OLD.requests_allowed,OLD.ebook_email_allowed,OLD.ebook_emails_per_hour,OLD.is_default,OLD.created_at,OLD.updated_at) THEN
  NEW.configuration_revision := nextval('access_group_configuration_revision_seq');
 ELSE
  NEW.configuration_revision := OLD.configuration_revision;
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

-- The addresses a profile sends books to. At most one is the default, and the
-- server keeps one while any exist. Profiles may live outside Postgres, so the
-- server deletes a profile's rows with it.
CREATE TABLE ebook_email_destinations (
    id text PRIMARY KEY,
    user_id integer NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    profile_id text NOT NULL,
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 60),
    address text NOT NULL CHECK (octet_length(address) BETWEEN 3 AND 320),
    is_default boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX ebook_email_destinations_address_uniq
    ON ebook_email_destinations (user_id, profile_id, lower(address));
CREATE UNIQUE INDEX ebook_email_destinations_default_uniq
    ON ebook_email_destinations (user_id, profile_id) WHERE is_default;

-- One row per accepted send, for its outcome and the account's hourly limit.
-- The client names the send, so a repeated request sends nothing twice. Rows
-- are pruned after a week and outlive their profile until then, so deleting a
-- profile doesn't reset the limit. There is no foreign key to the destination, the
-- item or the file: a send outlives them.
CREATE TABLE ebook_email_deliveries (
    user_id integer NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    profile_id text NOT NULL,
    id uuid NOT NULL,
    content_id text NOT NULL,
    file_id integer NOT NULL,
    destination_id text NOT NULL,
    destination_name text NOT NULL,
    state text NOT NULL DEFAULT 'running' CHECK (state IN ('running', 'succeeded', 'failed')),
    failure text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    PRIMARY KEY (user_id, profile_id, id)
);
CREATE INDEX ebook_email_deliveries_user_created_idx ON ebook_email_deliveries (user_id, created_at);

-- +goose Down
DROP TABLE ebook_email_deliveries;
DROP TABLE ebook_email_destinations;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION advance_access_group_configuration_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP = 'INSERT' THEN
  NEW.configuration_revision := nextval('access_group_configuration_revision_seq');
 ELSIF ROW(NEW.id,NEW.name,NEW.description,NEW.library_ids,NEW.max_playback_quality,
 NEW.download_allowed,NEW.download_transcode_allowed,NEW.transcode_allowed,NEW.audio_transcode_allowed,
 NEW.max_streams,NEW.conditional_live_streams,NEW.max_transcodes,NEW.max_remote_stream_bitrate_kbps,NEW.max_local_stream_bitrate_kbps,
 NEW.max_profiles,NEW.allowed_permissions,NEW.requests_allowed,NEW.is_default,NEW.created_at,NEW.updated_at)
 IS DISTINCT FROM ROW(OLD.id,OLD.name,OLD.description,OLD.library_ids,OLD.max_playback_quality,
 OLD.download_allowed,OLD.download_transcode_allowed,OLD.transcode_allowed,OLD.audio_transcode_allowed,
 OLD.max_streams,OLD.conditional_live_streams,OLD.max_transcodes,OLD.max_remote_stream_bitrate_kbps,OLD.max_local_stream_bitrate_kbps,
 OLD.max_profiles,OLD.allowed_permissions,OLD.requests_allowed,OLD.is_default,OLD.created_at,OLD.updated_at) THEN
  NEW.configuration_revision := nextval('access_group_configuration_revision_seq');
 ELSE
  NEW.configuration_revision := OLD.configuration_revision;
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

ALTER TABLE access_groups DROP COLUMN ebook_emails_per_hour, DROP COLUMN ebook_email_allowed;
