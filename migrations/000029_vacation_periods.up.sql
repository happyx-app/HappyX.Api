-- Several vacations per person. Each applies in every server the person is in (everywhere), or
-- only in the servers listed in vacation_guilds. by_admin marks one that someone who manages a
-- server set for the person there: it is always in exactly that one server. note is what the
-- person tells that server's admins, «¡Vacaciones!».
ALTER TABLE vacations ADD COLUMN everywhere BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE vacations ADD COLUMN by_admin BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE vacations ADD COLUMN note TEXT NOT NULL DEFAULT '' CHECK (char_length(note) <= 80);
-- notify_changed: the pending notice is about an admin changing one the person was already told
-- about, not setting a new one.
ALTER TABLE vacations ADD COLUMN notify_changed BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE vacation_guilds (
    vacation_id BIGINT NOT NULL REFERENCES vacations(id) ON DELETE CASCADE,
    guild_id    BIGINT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
    PRIMARY KEY (vacation_id, guild_id)
);
CREATE INDEX vacation_guilds_guild_idx ON vacation_guilds (guild_id, vacation_id);

-- The person's own was the one without a server. One with a server was set there by an admin,
-- unless the admin set their own; one whose setter erased their data was set by an admin too.
UPDATE vacations SET everywhere = TRUE WHERE guild_id IS NULL;
UPDATE vacations SET by_admin = set_by_discord_id <> user_discord_id WHERE guild_id IS NOT NULL;
INSERT INTO vacation_guilds (vacation_id, guild_id) SELECT id, guild_id FROM vacations WHERE guild_id IS NOT NULL;

DROP INDEX vacations_scope_idx;
DROP INDEX vacations_guild_idx;
ALTER TABLE vacations DROP COLUMN guild_id;
ALTER TABLE vacations ADD CONSTRAINT vacations_admin_scope CHECK (NOT (by_admin AND everywhere));
