-- Back to one vacation of each kind per person: their own, everywhere, and one per server set by
-- an admin. Each vacation keeps one of its servers; of several current ones of a kind, the
-- latest stays current and the others become history.
ALTER TABLE vacations DROP CONSTRAINT vacations_admin_scope;
ALTER TABLE vacations ADD COLUMN guild_id BIGINT REFERENCES guilds(id) ON DELETE CASCADE;
UPDATE vacations v SET guild_id = (SELECT min(vg.guild_id) FROM vacation_guilds vg WHERE vg.vacation_id = v.id)
WHERE NOT v.everywhere;
DELETE FROM vacations WHERE NOT everywhere AND guild_id IS NULL;
UPDATE vacations v SET archived = TRUE
WHERE NOT v.archived AND EXISTS (
    SELECT 1 FROM vacations w
    WHERE w.user_discord_id = v.user_discord_id AND NOT w.archived AND w.id > v.id
      AND w.guild_id IS NOT DISTINCT FROM v.guild_id);
DROP TABLE vacation_guilds;
ALTER TABLE vacations DROP COLUMN notify_changed;
ALTER TABLE vacations DROP COLUMN note;
ALTER TABLE vacations DROP COLUMN by_admin;
ALTER TABLE vacations DROP COLUMN everywhere;
CREATE UNIQUE INDEX vacations_scope_idx ON vacations (user_discord_id, COALESCE(guild_id, 0)) WHERE NOT archived;
CREATE INDEX vacations_guild_idx ON vacations (guild_id, ends_on);
