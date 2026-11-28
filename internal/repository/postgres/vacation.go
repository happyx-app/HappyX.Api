package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/happyx-app/HappyX.Api/internal/domain"
)

// --- Vacations ---

// VacationRepo stores vacations. A vacation applies in every server its person is in
// (everywhere), or in the servers listed in vacation_guilds, which ties it to those tenants. A
// removed vacation stays, archived, for the days before keepFrom.
type VacationRepo struct{ db *pgxpool.Pool }

func NewVacationRepo(db *pgxpool.Pool) *VacationRepo { return &VacationRepo{db: db} }

// dbtx is a pool or a transaction.
type dbtx interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

const vacationCols = `v.id, v.user_discord_id, v.everywhere, v.by_admin, v.starts_on, v.ends_on, v.note, v.set_by_discord_id, v.created_at`

func scanVacation(row pgx.Row, extra ...any) (domain.Vacation, error) {
	var v domain.Vacation
	err := row.Scan(append([]any{&v.ID, &v.UserDiscordID, &v.Everywhere, &v.ByAdmin, &v.From, &v.To, &v.Note, &v.SetByDiscordID, &v.CreatedAt}, extra...)...)
	v.From, v.To = domain.TruncateDay(v.From), domain.TruncateDay(v.To)
	return v, err
}

func (r *VacationRepo) list(ctx context.Context, q dbtx, sql string, args ...any) ([]domain.Vacation, error) {
	rows, err := q.Query(ctx, sql, args...)
	return collect(rows, err, func(row pgx.Row) (domain.Vacation, error) { return scanVacation(row) })
}

// withGuilds fills in the servers of the vacations that aren't everywhere, by name, and for the
// ones an admin set, the admin's name in that server. With inServer, only the servers where the
// person still is count, and a vacation left without any is dropped.
func withGuilds(ctx context.Context, q dbtx, vs []domain.Vacation, inServer bool) ([]domain.Vacation, error) {
	ids := make([]int64, 0, len(vs))
	for _, v := range vs {
		if !v.Everywhere {
			ids = append(ids, v.ID)
		}
	}
	if len(ids) == 0 {
		return vs, nil
	}
	rows, err := q.Query(ctx, `
		SELECT vg.vacation_id, g.discord_id, g.name, COALESCE(`+displayName("sm")+`, '')
		FROM vacation_guilds vg
		JOIN vacations v ON v.id = vg.vacation_id
		JOIN guilds g ON g.id = vg.guild_id
		LEFT JOIN members sm ON sm.guild_id = g.id AND sm.discord_id = v.set_by_discord_id AND v.by_admin
		WHERE vg.vacation_id = ANY($1)
		  AND (NOT $2 OR (g.active AND EXISTS (
		      SELECT 1 FROM members m WHERE m.guild_id = g.id AND m.discord_id = v.user_discord_id AND m.in_server)))
		ORDER BY lower(g.name), g.id`, ids, inServer)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	guilds := map[int64][]domain.VacationGuild{}
	setBy := map[int64]string{}
	for rows.Next() {
		var id int64
		var g domain.VacationGuild
		var name string
		if err := rows.Scan(&id, &g.DiscordID, &g.Name, &name); err != nil {
			return nil, err
		}
		guilds[id] = append(guilds[id], g)
		setBy[id] = name
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := vs[:0]
	for _, v := range vs {
		if !v.Everywhere {
			v.Guilds, v.SetByName = guilds[v.ID], setBy[v.ID]
			if len(v.Guilds) == 0 && inServer {
				continue
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// guildIDs resolves the vacation's servers to their rows. domain.ErrNotFound when one is unknown.
func guildIDs(ctx context.Context, q dbtx, v domain.Vacation) ([]int64, error) {
	want := make([]string, 0, len(v.Guilds))
	for _, g := range v.Guilds {
		want = append(want, g.DiscordID)
	}
	if len(want) == 0 {
		return nil, nil
	}
	rows, err := q.Query(ctx, `SELECT id FROM guilds WHERE discord_id = ANY($1)`, want)
	ids, err := collect(rows, err, func(row pgx.Row) (int64, error) {
		var id int64
		return id, row.Scan(&id)
	})
	if err != nil {
		return nil, err
	}
	if len(ids) != len(want) {
		return nil, domain.ErrNotFound
	}
	return ids, nil
}

// lockPerson makes the person's vacation writes wait for each other until the transaction ends,
// so two at the same time can't both pass the limit or overlap each other.
func lockPerson(ctx context.Context, tx pgx.Tx, userID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('vacations:' || $1, 0))`, userID)
	return err
}

// checkRoom is the limit and the overlaps: v against the person's other vacations of its kind
// that haven't ended.
func checkRoom(ctx context.Context, tx pgx.Tx, v domain.Vacation, today time.Time) error {
	rows, err := tx.Query(ctx, `SELECT `+vacationCols+` FROM vacations v
		WHERE v.user_discord_id = $1 AND v.by_admin = $2 AND NOT v.archived AND v.ends_on >= $3 AND v.id <> $4
		ORDER BY v.starts_on, v.id`, v.UserDiscordID, v.ByAdmin, today, v.ID)
	others, err := collect(rows, err, func(row pgx.Row) (domain.Vacation, error) { return scanVacation(row) })
	if err != nil {
		return err
	}
	if others, err = withGuilds(ctx, tx, others, false); err != nil {
		return err
	}
	same := 0
	for _, o := range others {
		if v.Overlaps(o) {
			return domain.VacationOverlapError{With: o}
		}
		// An admin's count in their server; the person's own count all together.
		if !v.ByAdmin || o.AppliesIn(v.Guilds[0].DiscordID) {
			same++
		}
	}
	if same >= domain.MaxUpcomingVacations {
		return domain.ErrTooManyVacations
	}
	return nil
}

// setGuilds stores the vacation's servers, replacing the ones it had.
func setGuilds(ctx context.Context, tx pgx.Tx, v domain.Vacation) error {
	ids, err := guildIDs(ctx, tx, v)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM vacation_guilds WHERE vacation_id = $1`, v.ID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO vacation_guilds (vacation_id, guild_id) SELECT $1, unnest($2::bigint[])`, v.ID, ids)
	return err
}

func (r *VacationRepo) get(ctx context.Context, q dbtx, id int64, lock bool) (domain.Vacation, error) {
	sql := `SELECT ` + vacationCols + ` FROM vacations v WHERE v.id = $1 AND NOT v.archived`
	if lock {
		sql += ` FOR UPDATE`
	}
	v, err := scanVacation(q.QueryRow(ctx, sql, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return v, domain.ErrNotFound
	}
	if err != nil {
		return v, err
	}
	vs, err := withGuilds(ctx, q, []domain.Vacation{v}, false)
	if err != nil {
		return v, err
	}
	return vs[0], nil
}

func (r *VacationRepo) Get(ctx context.Context, id int64) (domain.Vacation, error) {
	return r.get(ctx, r.db, id, false)
}

// write runs fn in a transaction that holds the person's lock.
func (r *VacationRepo) write(ctx context.Context, userID string, fn func(tx pgx.Tx) error) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }() // a no-op after Commit
	if err := lockPerson(ctx, tx, userID); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *VacationRepo) Add(ctx context.Context, v domain.Vacation, notify bool, today time.Time) (domain.Vacation, error) {
	var saved domain.Vacation
	err := r.write(ctx, v.UserDiscordID, func(tx pgx.Tx) error {
		if err := checkRoom(ctx, tx, v, domain.TruncateDay(today)); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `
			INSERT INTO vacations (user_discord_id, everywhere, by_admin, starts_on, ends_on, note, set_by_discord_id, notify_pending)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			RETURNING id`,
			v.UserDiscordID, v.Everywhere, v.ByAdmin, v.From, v.To, v.Note, v.SetByDiscordID, notify).Scan(&v.ID)
		if err != nil {
			return err
		}
		if err := setGuilds(ctx, tx, v); err != nil {
			return err
		}
		saved, err = r.get(ctx, tx, v.ID, false)
		return err
	})
	return saved, err
}

func (r *VacationRepo) Change(ctx context.Context, v domain.Vacation, notify bool, today time.Time) (domain.Vacation, error) {
	var saved domain.Vacation
	err := r.write(ctx, v.UserDiscordID, func(tx pgx.Tx) error {
		cur, err := r.get(ctx, tx, v.ID, true)
		if err != nil {
			return err
		}
		if cur.UserDiscordID != v.UserDiscordID || cur.ByAdmin != v.ByAdmin {
			return domain.ErrNotFound
		}
		if err := checkRoom(ctx, tx, v, domain.TruncateDay(today)); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			UPDATE vacations SET everywhere = $2, starts_on = $3, ends_on = $4, note = $5, set_by_discord_id = $6,
				-- Told about it already: the next notice says it changed.
				notify_changed = CASE WHEN $7 THEN notify_changed OR NOT notify_pending ELSE notify_changed END,
				notify_pending = notify_pending OR $7
			WHERE id = $1`, v.ID, v.Everywhere, v.From, v.To, v.Note, v.SetByDiscordID, notify)
		if err != nil {
			return err
		}
		if err := setGuilds(ctx, tx, v); err != nil {
			return err
		}
		saved, err = r.get(ctx, tx, v.ID, false)
		return err
	})
	return saved, err
}

func (r *VacationRepo) Delete(ctx context.Context, id int64, keepFrom time.Time) error {
	v, err := r.Get(ctx, id)
	if err != nil {
		return err
	}
	return r.write(ctx, v.UserDiscordID, func(tx pgx.Tx) error {
		v, err := r.get(ctx, tx, id, true)
		if err != nil {
			return err
		}
		// The days already gone stay, archived, so they keep not counting against anyone.
		if v.From.Before(domain.TruncateDay(keepFrom)) {
			_, err = tx.Exec(ctx, `
				UPDATE vacations SET archived = TRUE, notify_pending = FALSE, ends_on = LEAST(ends_on, $2::date - 1)
				WHERE id = $1`, id, domain.TruncateDay(keepFrom))
		} else {
			_, err = tx.Exec(ctx, `DELETE FROM vacations WHERE id = $1`, id)
		}
		return err
	})
}

// appliesIn is the SQL for «v applies in the guild g»: everywhere, or listed there.
const appliesIn = `(v.everywhere OR EXISTS (SELECT 1 FROM vacation_guilds w WHERE w.vacation_id = v.id AND w.guild_id = g.id))`

func (r *VacationRepo) EndCovering(ctx context.Context, userID, guildID string, day, last time.Time) ([]domain.Vacation, error) {
	var ended []domain.Vacation
	err := r.write(ctx, userID, func(tx pgx.Tx) error {
		vs, err := r.list(ctx, tx, `SELECT `+vacationCols+` FROM vacations v JOIN guilds g ON g.discord_id = $2
			WHERE v.user_discord_id = $1 AND NOT v.archived AND `+appliesIn+`
			AND v.starts_on <= $3 AND v.ends_on >= $3
			ORDER BY v.by_admin, v.starts_on, v.id
			FOR UPDATE OF v`, userID, guildID, day)
		if err != nil {
			return err
		}
		if ended, err = withGuilds(ctx, tx, vs, false); err != nil {
			return err
		}
		for _, v := range ended {
			// The days already gone stay vacation, so they keep not counting against anyone.
			if v.From.After(domain.TruncateDay(last)) {
				_, err = tx.Exec(ctx, `DELETE FROM vacations WHERE id = $1`, v.ID)
			} else {
				_, err = tx.Exec(ctx, `UPDATE vacations SET ends_on = $2 WHERE id = $1`, v.ID, domain.TruncateDay(last))
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	return ended, err
}

func (r *VacationRepo) ForUser(ctx context.Context, userID string, since time.Time) ([]domain.Vacation, error) {
	vs, err := r.list(ctx, r.db, `SELECT `+vacationCols+` FROM vacations v
		WHERE v.user_discord_id = $1 AND v.ends_on >= $2 AND NOT v.archived
		ORDER BY v.starts_on, v.by_admin, v.id`, userID, since)
	if err != nil {
		return nil, err
	}
	return withGuilds(ctx, r.db, vs, true)
}

func (r *VacationRepo) History(ctx context.Context, userID string, since time.Time) ([]domain.Vacation, error) {
	vs, err := r.list(ctx, r.db, `SELECT `+vacationCols+` FROM vacations v
		WHERE v.user_discord_id = $1 AND v.ends_on >= $2
		ORDER BY v.starts_on, v.id`, userID, since)
	if err != nil {
		return nil, err
	}
	return withGuilds(ctx, r.db, vs, false)
}

func (r *VacationRepo) ForGuild(ctx context.Context, guildID string, since time.Time) ([]domain.Vacation, error) {
	// A member who left the server is no longer listed. Admins see the vacations that apply in
	// their server, not the person's other servers: only this one is filled in.
	rows, err := r.db.Query(ctx, `SELECT `+vacationCols+`, g.discord_id, g.name, m.username, `+displayName("m")+`,
			COALESCE((SELECT `+displayName("sm")+` FROM members sm WHERE sm.guild_id = g.id AND sm.discord_id = v.set_by_discord_id AND v.by_admin), '')
		FROM vacations v
		JOIN guilds g ON g.discord_id = $1
		JOIN members m ON m.guild_id = g.id AND m.discord_id = v.user_discord_id AND m.in_server
		WHERE `+appliesIn+` AND v.ends_on >= $2 AND NOT v.archived
		ORDER BY v.starts_on, lower(`+displayName("m")+`), v.by_admin, v.id`, guildID, since)
	return collect(rows, err, func(row pgx.Row) (domain.Vacation, error) {
		var g domain.VacationGuild
		var username, name, setBy string
		v, err := scanVacation(row, &g.DiscordID, &g.Name, &username, &name, &setBy)
		v.Username, v.DisplayName, v.SetByName = username, name, setBy
		if !v.Everywhere {
			v.Guilds = []domain.VacationGuild{g}
		}
		return v, err
	})
}

func (r *VacationRepo) PendingNotices(ctx context.Context) ([]domain.Vacation, error) {
	rows, err := r.db.Query(ctx, `SELECT `+vacationCols+`, v.notify_changed FROM vacations v
		WHERE v.notify_pending AND v.by_admin AND NOT v.archived
		AND EXISTS (SELECT 1 FROM vacation_guilds vg JOIN guilds g ON g.id = vg.guild_id WHERE vg.vacation_id = v.id AND g.active)
		ORDER BY v.id LIMIT 100`)
	vs, err := collect(rows, err, func(row pgx.Row) (domain.Vacation, error) {
		var changed bool
		v, err := scanVacation(row, &changed)
		v.NoticeChanged = changed
		return v, err
	})
	if err != nil {
		return nil, err
	}
	return withGuilds(ctx, r.db, vs, false)
}

func (r *VacationRepo) DoneNotice(ctx context.Context, id int64) error {
	tag, err := r.db.Exec(ctx, `UPDATE vacations SET notify_pending = FALSE, notify_changed = FALSE WHERE id = $1 AND notify_pending`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// DeleteEndedBefore also deletes the vacations left without a server, once those servers were
// deleted from HappyX.
func (r *VacationRepo) DeleteEndedBefore(ctx context.Context, before time.Time) (int, error) {
	tag, err := r.db.Exec(ctx, `DELETE FROM vacations v
		WHERE v.ends_on < $1 OR (NOT v.everywhere AND NOT EXISTS (SELECT 1 FROM vacation_guilds vg WHERE vg.vacation_id = v.id))`, before)
	return int(tag.RowsAffected()), err
}
