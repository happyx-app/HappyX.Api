// Package usecase implements HappyX's application logic. It depends only on the domain
// and on the repository interfaces declared here; storage lives in adapters.
package usecase

import (
	"context"
	"time"

	"github.com/happyx-app/HappyX.Api/internal/domain"
)

// Every repository method that reads or writes tenant data takes the guild's Discord ID,
// so implementations can (and must) scope each query to a single guild.

type GuildRepository interface {
	// Upsert creates the guild or, if it exists, updates its name and reactivates it. The
	// admin and settings of an existing guild are kept.
	Upsert(ctx context.Context, g domain.Guild) (domain.Guild, error)
	Get(ctx context.Context, guildID string) (domain.Guild, error)
	ListActive(ctx context.Context) ([]domain.Guild, error)
	// ListVisible returns the active guilds whose admin is userID, whose Discord ID is in
	// guildIDs, or where userID is in the server and has a grant, directly or through a role.
	ListVisible(ctx context.Context, userID string, guildIDs []string) ([]domain.Guild, error)
	// ListJoined returns the active guilds where userID is a member taking part (not paused).
	ListJoined(ctx context.Context, userID string) ([]domain.Guild, error)
	// ListInServer returns the active guilds where userID is in the Discord server, whether or
	// not they paused the survey.
	ListInServer(ctx context.Context, userID string) ([]domain.Guild, error)
	// UpdateConfig sets the guild's admin and settings in one write.
	UpdateConfig(ctx context.Context, guildID, adminID string, s domain.GuildSettings) (domain.Guild, error)
	// Deactivate marks the guild as left by the bot at the given time. Its data is kept until
	// DeleteLeftBefore.
	Deactivate(ctx context.Context, guildID string, at time.Time) error
	// Delete removes the guild and all its data, and records it in the removal queue so the
	// bot leaves the server.
	Delete(ctx context.Context, guildID string) error
	// DeleteLeftBefore deletes, with all their data, the guilds the bot left before the given
	// time, and returns their Discord IDs.
	DeleteLeftBefore(ctx context.Context, before time.Time) ([]string, error)
	// ListRemovals returns the deleted guilds the bot still has to leave.
	ListRemovals(ctx context.Context) ([]string, error)
	// Removing reports whether the guild is in the removal queue.
	Removing(ctx context.Context, guildID string) (bool, error)
	// DoneRemoving takes the guild off the removal queue.
	DoneRemoving(ctx context.Context, guildID string) error
}

type MemberRepository interface {
	// Upsert creates the member (active unless setActive says otherwise) or updates its
	// names (an empty display name keeps the stored one). An existing member's active flag only changes when setActive is non-nil, so a
	// bulk sync never re-subscribes someone who opted out.
	Upsert(ctx context.Context, m domain.Member, setActive *bool) (domain.Member, error)
	// SyncMany upserts members of one guild in a single transaction, refreshing their names
	// and roles. Existing members keep their opt-in state; new ones are opted in.
	SyncMany(ctx context.Context, guildID string, ms []domain.Member) error
	Get(ctx context.Context, guildID, userID string) (domain.Member, error)
	ListActive(ctx context.Context, guildID string) ([]domain.Member, error)
	// ListInServer returns the members still in the Discord server, opted in or not, by name.
	ListInServer(ctx context.Context, guildID string) ([]domain.Member, error)
	Deactivate(ctx context.Context, guildID, userID string) error
	// Left deactivates the member and records they left the Discord server.
	Left(ctx context.Context, guildID, userID string) error
}

type AccessRepository interface {
	// ReplaceRoles sets the guild's roles and drops the grants to roles that no longer exist.
	ReplaceRoles(ctx context.Context, guildID string, roles []domain.Role) error
	// ListRoles returns the guild's roles, highest first as in Discord.
	ListRoles(ctx context.Context, guildID string) ([]domain.Role, error)
	// ReplaceChannels sets the guild's channels and clears its kudos and team channels if they
	// were deleted.
	ReplaceChannels(ctx context.Context, guildID string, channels []domain.Channel) error
	// ListChannels returns the guild's channels in Discord's order.
	ListChannels(ctx context.Context, guildID string) ([]domain.Channel, error)
	ListGrants(ctx context.Context, guildID string) ([]domain.AccessGrant, error)
	// SetAccess sets the guild's main admin and replaces its grants in one write.
	SetAccess(ctx context.Context, guildID, adminID string, grants []domain.AccessGrant) error
}

type DispatchRepository interface {
	// Claim records that kind was sent to the guild for period. It returns false if it
	// had already been claimed, unless that claim was released and has tries left.
	Claim(ctx context.Context, guildID string, kind domain.DispatchKind, period time.Time, maxAttempts int) (bool, error)
	// Held reports whether a claim for the period stands (it was taken and not given back).
	Held(ctx context.Context, guildID string, kind domain.DispatchKind, period time.Time) (bool, error)
	// Release gives back a claim whose send reached nobody, so it can be claimed again.
	// domain.ErrNotFound when it wasn't claimed or is already released.
	Release(ctx context.Context, guildID string, kind domain.DispatchKind, period time.Time) error
	// Finish records how many people a claimed dispatch went to, how many DMs failed and, of
	// those, how many because the person has DMs closed.
	// domain.ErrNotFound when it wasn't claimed.
	Finish(ctx context.Context, guildID string, kind domain.DispatchKind, period time.Time, recipients, failed, closed int) error
	// ListFinished returns the dispatches of kind with periods in [from, to] whose recipients
	// the bot reported, oldest first.
	ListFinished(ctx context.Context, guildID string, kind domain.DispatchKind, from, to time.Time) ([]domain.DispatchStat, error)
}

type MoodRepository interface {
	// Upsert stores the member's mood for e.Day, replacing an earlier answer for that day.
	// With keepMessage, an earlier answer's comment stays and e.Message is ignored.
	Upsert(ctx context.Context, e domain.MoodEntry, keepMessage bool) (domain.MoodEntry, error)
	ListBetween(ctx context.Context, guildID string, from, to time.Time) ([]domain.MoodEntry, error)
	// ListForUser returns one person's own answers in every guild, oldest first.
	ListForUser(ctx context.Context, userID string, from, to time.Time) ([]domain.MoodEntry, error)
	// Streaks returns each active member's answering streak up to today (see domain.Streak),
	// reading answers from `from`. Members without one are left out.
	Streaks(ctx context.Context, guildID string, workingDays domain.Weekdays, from, today time.Time) (map[string]int, error)
	// AnsweredSince returns the Discord IDs of the guild's members with an answer for `since` or later.
	AnsweredSince(ctx context.Context, guildID string, since time.Time) (map[string]bool, error)
}

type KudosRepository interface {
	// Create stores kudos between two existing members of the guild and returns it with both
	// usernames filled in.
	Create(ctx context.Context, k domain.Kudos) (domain.Kudos, error)
	CountGivenOn(ctx context.Context, guildID, giverID string, day time.Time) (int, error)
	// ListBetween returns the guild's kudos in [from, to], oldest first.
	ListBetween(ctx context.Context, guildID string, from, to time.Time) ([]domain.Kudos, error)
}

type GameRepository interface {
	// CreateRound stores the guild's round for r.Week, or returns the existing one unchanged.
	// r.ProposerDiscordID, when set, names the member whose proposal it is.
	CreateRound(ctx context.Context, r domain.GameRound) (domain.GameRound, error)
	GetRound(ctx context.Context, guildID string, week time.Time) (domain.GameRound, error)
	// ListRounds returns the guild's rounds whose week is between from and to, both included,
	// newest first.
	ListRounds(ctx context.Context, guildID string, from, to time.Time) ([]domain.GameRound, error)
	// UpsertAnswer stores the member's answer to the round, replacing an earlier one.
	UpsertAnswer(ctx context.Context, a domain.GameAnswer) (domain.GameAnswer, error)
	// ListAnswers returns the round's answers by members still taking part, in a random but
	// stable order, with their usernames.
	ListAnswers(ctx context.Context, guildID string, week time.Time) ([]domain.GameAnswer, error)
	// ReplaceGuesses replaces everything guesserID guessed in the round with guesses.
	ReplaceGuesses(ctx context.Context, guildID string, week time.Time, guesserID string, guesses []domain.GameGuess) error
	// ListGuesses returns the round's guesses by members still taking part.
	ListGuesses(ctx context.Context, guildID string, week time.Time) ([]domain.GameGuess, error)
	// ListAnswersBetween and ListGuessesBetween are ListAnswers and ListGuesses for every round
	// whose week is between from and to, both included, keyed by week.
	ListAnswersBetween(ctx context.Context, guildID string, from, to time.Time) (map[time.Time][]domain.GameAnswer, error)
	ListGuessesBetween(ctx context.Context, guildID string, from, to time.Time) (map[time.Time][]domain.GameGuess, error)
	// UpsertProposal stores the member's question for p.Week, replacing an earlier one.
	UpsertProposal(ctx context.Context, p domain.GameProposal) (domain.GameProposal, error)
	// ListProposals returns the questions proposed for week by members still taking part.
	ListProposals(ctx context.Context, guildID string, week time.Time) ([]domain.GameProposal, error)
}

type PrivacyRepository interface {
	// UserData returns everything stored about userID, in every guild, including guilds the bot
	// left that are still kept.
	UserData(ctx context.Context, userID string) (domain.UserData, error)
	// EraseUser deletes userID's answers, kudos given and received, everything they did in
	// «Who's who?», their drawings on the team canvas and their vacations, in every guild. Their
	// member rows stay, paused and without a username, so the bot doesn't send them the survey
	// again; Discord IDs are kept only for that.
	EraseUser(ctx context.Context, userID string) error
	// GuildData returns everything stored about the guild.
	GuildData(ctx context.Context, guildID string) (domain.GuildData, error)
}

type CanvasRepository interface {
	// List returns the guild's canvas, oldest stroke first, with the authors' usernames, and the
	// canvas version.
	List(ctx context.Context, guildID string) ([]domain.CanvasStroke, int64, error)
	// Version returns the guild's canvas version, which goes up on every change.
	Version(ctx context.Context, guildID string) (int64, error)
	// Add stores s, drawn by s.AuthorDiscordID, and returns it with the new version. It checks the
	// limits in the same write, so requests at the same time can't get past them:
	// domain.ErrTooMany when the author added domain.MaxCanvasStrokesPerMinute strokes since
	// `since`, domain.ErrCanvasFull when the canvas holds domain.MaxCanvasStrokes, and
	// domain.ErrNotFound when the author isn't a member of the guild.
	Add(ctx context.Context, s domain.CanvasStroke, since time.Time) (domain.CanvasStroke, int64, error)
	// DeleteDrawing deletes the drawing's strokes, only authorID's when it is set, and returns
	// how many it deleted and the new version.
	DeleteDrawing(ctx context.Context, guildID, drawingID, authorID string) (int, int64, error)
	// Clear deletes every stroke in the guild's canvas and returns the new version.
	Clear(ctx context.Context, guildID string) (int64, error)
}

type VacationRepository interface {
	// Get returns the vacation, unless it was removed. domain.ErrNotFound when there is none.
	Get(ctx context.Context, id int64) (domain.Vacation, error)
	// Add stores v. In the same write, so requests at the same time can't get past it, it checks
	// v against the person's vacations of its kind that end on today or later:
	// domain.ErrTooManyVacations when they have domain.MaxUpcomingVacations (in v's server, for an
	// admin's), and domain.VacationOverlapError when v overlaps one. notify marks v for the bot to
	// tell the person by DM. domain.ErrNotFound when one of its servers is unknown.
	Add(ctx context.Context, v domain.Vacation, notify bool, today time.Time) (domain.Vacation, error)
	// Change replaces the dates, servers, note and setter of the vacation v.ID, of v's person and
	// kind, with Add's checks. notify marks it for the bot to tell the person by DM.
	// domain.ErrNotFound when there is no such vacation.
	Change(ctx context.Context, v domain.Vacation, notify bool, today time.Time) (domain.Vacation, error)
	// Delete removes the vacation, keeping its days before keepFrom as history (see History).
	// domain.ErrNotFound when there is none.
	Delete(ctx context.Context, id int64, keepFrom time.Time) error
	// EndCovering ends the person's vacations that apply in guildID and cover day: they now end on
	// last, and one starting after last is removed. Later ones stay. It returns them as they were.
	EndCovering(ctx context.Context, userID, guildID string, day, last time.Time) ([]domain.Vacation, error)
	// ForUser returns the person's vacations that end on since or later, their own and the ones
	// admins set, by start date. Only the servers where they still are count: a vacation left
	// without any isn't listed.
	ForUser(ctx context.Context, userID string, since time.Time) ([]domain.Vacation, error)
	// History returns every day off the person had that ends on since or later: their current
	// vacations and the past days of removed ones, by start date.
	History(ctx context.Context, userID string, since time.Time) ([]domain.Vacation, error)
	// ForGuild returns the vacations that apply in the guild to its members still in the server,
	// that end on since or later, with the members' names, by start date. Of the servers a
	// vacation applies in, only this guild is filled in.
	ForGuild(ctx context.Context, guildID string, since time.Time) ([]domain.Vacation, error)
	// PendingNotices returns vacations an admin set, in active guilds, that the bot has yet to tell
	// the person about.
	PendingNotices(ctx context.Context) ([]domain.Vacation, error)
	// DoneNotice records the bot told the person. domain.ErrNotFound when nothing was pending.
	DoneNotice(ctx context.Context, id int64) error
	// DeleteEndedBefore deletes the vacations that ended before the day, and the ones whose
	// servers were all deleted, and returns how many.
	DeleteEndedBefore(ctx context.Context, before time.Time) (int, error)
}

// Clock lets tests control "today".
type Clock func() time.Time

// TeamNoteRepository stores what admins told the team after a report.
type TeamNoteRepository interface {
	// Create stores the note. The author must be a member of the guild (domain.ErrNotFound if not),
	// and the period must have no note yet (domain.ErrTeamNoteTold if it has).
	Create(ctx context.Context, n domain.TeamNote) (domain.TeamNote, error)
	Get(ctx context.Context, guildID string, id int64) (domain.TeamNote, error)
	UpdateBody(ctx context.Context, guildID string, id int64, body string) (domain.TeamNote, error)
	Delete(ctx context.Context, guildID string, id int64) error
	// Latest returns the last note published on a day from since up to before until.
	Latest(ctx context.Context, guildID string, since, until time.Time) (domain.TeamNote, error)
	// ForPeriod returns the last note about the report period from..to.
	ForPeriod(ctx context.Context, guildID string, from, to time.Time) (domain.TeamNote, error)
}

// ChannelPostRepository stores the messages HappyX keeps in a channel, one of each kind per guild.
type ChannelPostRepository interface {
	Get(ctx context.Context, guildID, kind string) (domain.ChannelPost, error)
	// Put stores where the guild's post of that kind is, replacing the one before. The guild
	// must exist (domain.ErrNotFound if not).
	Put(ctx context.Context, p domain.ChannelPost) (domain.ChannelPost, error)
	Delete(ctx context.Context, guildID, kind string) error
}

// TeamEventRepository stores the events marked on a guild's chart. Every call is scoped to the
// guild: an id from another guild is domain.ErrNotFound.
type TeamEventRepository interface {
	// ForGuild returns the guild's events that touch [from, to], by start date.
	ForGuild(ctx context.Context, guildID string, from, to time.Time) ([]domain.TeamEvent, error)
	// Count returns how many events the guild has.
	Count(ctx context.Context, guildID string) (int, error)
	Create(ctx context.Context, e domain.TeamEvent) (domain.TeamEvent, error)
	Update(ctx context.Context, e domain.TeamEvent) (domain.TeamEvent, error)
	Delete(ctx context.Context, guildID string, id int64) error
}
