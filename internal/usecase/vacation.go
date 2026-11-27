package usecase

import (
	"context"
	"time"

	"github.com/happyx-app/HappyX.Api/internal/domain"
)

// WithVacations gives the Service the vacations' storage. Without it nobody is ever on vacation
// and setting one fails with domain.ErrNotFound.
func (s *Service) WithVacations(v VacationRepository) *Service {
	s.vacations = v
	return s
}

// errNoVacations is what writes return when the Service has no vacation storage (the demo).
var errNoVacations = domain.ErrNotFound

// utcYesterday is the earliest "today" anywhere: a vacation set without a server is checked
// against it, so nobody ahead of UTC is told their last day has passed.
func (s *Service) utcYesterday() time.Time {
	return domain.TruncateDay(s.now().UTC()).AddDate(0, 0, -1)
}

// vacationsIn returns the person's vacations that apply in guildID and end on since or later.
func (s *Service) vacationsIn(ctx context.Context, userID, guildID string, since time.Time) (domain.Vacations, error) {
	if s.vacations == nil {
		return nil, nil
	}
	all, err := s.vacations.ForUser(ctx, userID, since)
	if err != nil {
		return nil, err
	}
	var out domain.Vacations
	for _, v := range all {
		if v.AppliesIn(guildID) {
			out = append(out, v)
		}
	}
	return out, nil
}

// onVacation returns the Discord IDs of the guild's members whose vacation covers day.
func (s *Service) onVacation(ctx context.Context, guildID string, day time.Time) (map[string]bool, error) {
	if s.vacations == nil {
		return nil, nil
	}
	vs, err := s.vacations.ForGuild(ctx, guildID, day)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, v := range vs {
		if v.Covers(day) {
			out[v.UserDiscordID] = true
		}
	}
	return out, nil
}

// --- The person's own, from the web or the bot ---

// VacationInput is a vacation as the person fills it in: its days, where it applies (every
// server, or the ones in GuildIDs) and the note for those servers' admins.
type VacationInput struct {
	From, To   time.Time
	Everywhere bool
	GuildIDs   []string
	Note       string
}

// UserVacations returns the person's vacations that haven't ended, their own and the ones admins
// set for them, by start date.
func (s *Service) UserVacations(ctx context.Context, userID string) ([]domain.Vacation, error) {
	if err := domain.ValidateDiscordID("discord_user_id", userID); err != nil {
		return nil, err
	}
	if s.vacations == nil {
		return nil, nil
	}
	return s.vacations.ForUser(ctx, userID, s.utcYesterday())
}

// AddUserVacation adds one of the person's own vacations.
func (s *Service) AddUserVacation(ctx context.Context, userID string, in VacationInput) (domain.Vacation, error) {
	if s.vacations == nil {
		return domain.Vacation{}, errNoVacations
	}
	vac, err := s.ownVacation(ctx, userID, in, nil)
	if err != nil {
		return domain.Vacation{}, err
	}
	return s.vacations.Add(ctx, vac, false, s.utcYesterday())
}

// ChangeUserVacation changes one of the person's own vacations. Once it started, its first day
// and its servers stay: only its last day and its note can change.
func (s *Service) ChangeUserVacation(ctx context.Context, userID string, id int64, in VacationInput) (domain.Vacation, error) {
	if s.vacations == nil {
		return domain.Vacation{}, errNoVacations
	}
	cur, err := s.vacations.Get(ctx, id)
	if err != nil {
		return domain.Vacation{}, err
	}
	if cur.UserDiscordID != userID || cur.ByAdmin {
		return domain.Vacation{}, domain.ErrNotFound
	}
	today := s.utcYesterday()
	if cur.Started(today) {
		if !domain.TruncateDay(in.From).Equal(cur.From) {
			return domain.Vacation{}, domain.ValidationError{Reason: "the vacation has started: its first day can't change"}
		}
		in.Everywhere, in.GuildIDs = cur.Everywhere, nil
		for _, g := range cur.Guilds {
			in.GuildIDs = append(in.GuildIDs, g.DiscordID)
		}
	}
	vac, err := s.ownVacation(ctx, userID, in, &cur)
	if err != nil {
		return domain.Vacation{}, err
	}
	vac.ID = id
	return s.vacations.Change(ctx, vac, false, today)
}

// DeleteUserVacation removes one of the person's vacations: their own, or one an admin set for
// them, since the survey is theirs to get back. Its days already gone stay, so they keep not
// counting against them.
func (s *Service) DeleteUserVacation(ctx context.Context, userID string, id int64) error {
	if s.vacations == nil {
		return errNoVacations
	}
	cur, err := s.vacations.Get(ctx, id)
	if err != nil {
		return err
	}
	if cur.UserDiscordID != userID {
		return domain.ErrNotFound
	}
	return s.vacations.Delete(ctx, id, s.utcYesterday())
}

// ownVacation builds and checks the person's own vacation from what they filled in. Its servers
// must be ones they are in, except the ones it already had (cur).
func (s *Service) ownVacation(ctx context.Context, userID string, in VacationInput, cur *domain.Vacation) (domain.Vacation, error) {
	vac := domain.Vacation{
		UserDiscordID: userID, SetByDiscordID: userID, Everywhere: in.Everywhere,
		From: domain.TruncateDay(in.From), To: domain.TruncateDay(in.To), Note: domain.CleanVacationNote(in.Note),
	}
	seen := map[string]bool{}
	for _, id := range in.GuildIDs {
		if !seen[id] {
			seen[id] = true
			vac.Guilds = append(vac.Guilds, domain.VacationGuild{DiscordID: id})
		}
	}
	if err := vac.Validate(s.utcYesterday()); err != nil {
		return domain.Vacation{}, err
	}
	if len(vac.Guilds) == 0 {
		return vac, nil
	}
	mine, err := s.guilds.ListInServer(ctx, userID)
	if err != nil {
		return domain.Vacation{}, err
	}
	allowed := map[string]bool{}
	for _, g := range mine {
		allowed[g.DiscordID] = true
	}
	if cur != nil {
		for _, g := range cur.Guilds {
			allowed[g.DiscordID] = true
		}
	}
	for _, g := range vac.Guilds {
		if !allowed[g.DiscordID] {
			return domain.Vacation{}, domain.ErrNotFound
		}
	}
	return vac, nil
}

// MyVacations, AddMyVacation, ChangeMyVacation and DeleteMyVacation are the above for the web's
// viewer.
func (s *Service) MyVacations(ctx context.Context, v domain.Viewer) ([]domain.Vacation, error) {
	if v.DiscordID == "" {
		return nil, nil
	}
	return s.UserVacations(ctx, v.DiscordID)
}

func (s *Service) AddMyVacation(ctx context.Context, v domain.Viewer, in VacationInput) (domain.Vacation, error) {
	return s.AddUserVacation(ctx, v.DiscordID, in)
}

func (s *Service) ChangeMyVacation(ctx context.Context, v domain.Viewer, id int64, in VacationInput) (domain.Vacation, error) {
	return s.ChangeUserVacation(ctx, v.DiscordID, id, in)
}

func (s *Service) DeleteMyVacation(ctx context.Context, v domain.Viewer, id int64) error {
	return s.DeleteUserVacation(ctx, v.DiscordID, id)
}

// MyVacationGuilds returns the servers the viewer's vacations can be in: the active ones they are in.
func (s *Service) MyVacationGuilds(ctx context.Context, v domain.Viewer) ([]domain.Guild, error) {
	if v.DiscordID == "" {
		return nil, nil
	}
	return s.guilds.ListInServer(ctx, v.DiscordID)
}

// --- From the bot, in a server ---

// MemberVacations returns the vacations that apply to the member in the guild and haven't ended.
func (s *Service) MemberVacations(ctx context.Context, guildID, userID string) (domain.Vacations, error) {
	g, err := s.activeGuild(ctx, guildID)
	if err != nil {
		return nil, err
	}
	return s.vacationsIn(ctx, userID, guildID, s.today(g))
}

// EndMemberVacations is /happyx resume: the member is back, so the vacations that apply in the
// guild and cover today, their own and the ones set for them, end. Before today's survey goes out
// they end yesterday, and the survey reaches them today. Once it went out without them, today
// stays vacation: otherwise it would count as a day they didn't answer, and break their streak.
// The days already gone stay vacation, and vacations planned for later stay too. It returns the
// ones it ended, as they were; having none is fine.
func (s *Service) EndMemberVacations(ctx context.Context, guildID, userID string) ([]domain.Vacation, error) {
	g, err := s.activeGuild(ctx, guildID)
	if err != nil {
		return nil, err
	}
	if s.vacations == nil {
		return nil, nil
	}
	today, last := s.today(g), s.today(g).AddDate(0, 0, -1)
	// Whether today's survey went out is what the bot recorded, not the configured hour: a send
	// that was late, or failed and was given back, still has to reach them.
	sent, err := s.dispatches.Held(ctx, guildID, domain.DispatchSurvey, today)
	if err != nil {
		return nil, err
	}
	if sent {
		last = today
	}
	return s.vacations.EndCovering(ctx, userID, guildID, today, last)
}

// VacationNotices returns the vacations admins set that the bot has yet to tell the person about.
func (s *Service) VacationNotices(ctx context.Context) ([]domain.Vacation, error) {
	if s.vacations == nil {
		return nil, nil
	}
	return s.vacations.PendingNotices(ctx)
}

// DoneVacationNotice records that the bot told the person about the vacation.
func (s *Service) DoneVacationNotice(ctx context.Context, id int64) error {
	if s.vacations == nil {
		return errNoVacations
	}
	return s.vacations.DoneNotice(ctx, id)
}

// DeleteOldVacations deletes the vacations that ended more than domain.VacationRetention days ago,
// once they can no longer matter to anyone's streak, and the ones left without a server.
func (s *Service) DeleteOldVacations(ctx context.Context) (int, error) {
	if s.vacations == nil {
		return 0, nil
	}
	return s.vacations.DeleteEndedBefore(ctx, s.utcYesterday().AddDate(0, 0, -domain.VacationRetention))
}

// --- Admins, on the dashboard ---

// GuildVacations is what the dashboard's vacations card shows: the vacations that apply in the
// guild to its members and haven't ended, and who can be given one.
type GuildVacations struct {
	Guild     domain.Guild
	Vacations []domain.Vacation
	Members   []domain.Member // in the server, by name
}

// ListGuildVacations needs the "manage" level, like the rest of the settings.
func (s *Service) ListGuildVacations(ctx context.Context, v domain.Viewer, guildID string) (GuildVacations, error) {
	g, err := s.ViewerGuild(ctx, v, guildID, domain.AccessManage)
	if err != nil {
		return GuildVacations{}, err
	}
	out := GuildVacations{Guild: g}
	if out.Members, err = s.members.ListInServer(ctx, guildID); err != nil {
		return out, err
	}
	if s.vacations != nil {
		if out.Vacations, err = s.vacations.ForGuild(ctx, guildID, s.today(g)); err != nil {
			return out, err
		}
	}
	return out, nil
}

// guildVacation builds the vacation an admin sets for a member in this guild only, for when they
// forgot to. One an admin sets for themselves is their own, in this server.
func (s *Service) guildVacation(ctx context.Context, v domain.Viewer, g domain.Guild, userID string, from, to time.Time) (domain.Vacation, error) {
	m, err := s.members.Get(ctx, g.DiscordID, userID)
	if err != nil {
		return domain.Vacation{}, err
	}
	if !m.InServer {
		return domain.Vacation{}, domain.ErrNotFound
	}
	vac := domain.Vacation{
		UserDiscordID: userID, SetByDiscordID: v.DiscordID, ByAdmin: userID != v.DiscordID,
		Guilds: []domain.VacationGuild{{DiscordID: g.DiscordID, Name: g.Name}},
		From:   domain.TruncateDay(from), To: domain.TruncateDay(to),
		Username: m.Username, DisplayName: m.DisplayName,
	}
	return vac, vac.Validate(s.today(g))
}

// AddGuildVacation sets a member's vacation in this guild. The bot tells them by DM, unless the
// admin set their own.
func (s *Service) AddGuildVacation(ctx context.Context, v domain.Viewer, guildID, userID string, from, to time.Time) (domain.Vacation, error) {
	g, err := s.ViewerGuild(ctx, v, guildID, domain.AccessManage)
	if err != nil {
		return domain.Vacation{}, err
	}
	if s.vacations == nil {
		return domain.Vacation{}, errNoVacations
	}
	vac, err := s.guildVacation(ctx, v, g, userID, from, to)
	if err != nil {
		return domain.Vacation{}, err
	}
	saved, err := s.vacations.Add(ctx, vac, vac.ByAdmin, s.today(g))
	saved.Username, saved.DisplayName = vac.Username, vac.DisplayName
	return saved, err
}

// adminVacation returns the vacation id an admin set in this guild: the only ones admins can
// change or remove. A member's own vacation is theirs.
func (s *Service) adminVacation(ctx context.Context, g domain.Guild, id int64) (domain.Vacation, error) {
	cur, err := s.vacations.Get(ctx, id)
	if err != nil {
		return cur, err
	}
	if !cur.ByAdmin || !cur.AppliesIn(g.DiscordID) {
		return cur, domain.ErrNotFound
	}
	return cur, nil
}

// ChangeGuildVacation changes the dates of a vacation set in this guild; the bot tells the member
// again. Once it started, only its last day can change.
func (s *Service) ChangeGuildVacation(ctx context.Context, v domain.Viewer, guildID string, id int64, from, to time.Time) (domain.Vacation, error) {
	g, err := s.ViewerGuild(ctx, v, guildID, domain.AccessManage)
	if err != nil {
		return domain.Vacation{}, err
	}
	if s.vacations == nil {
		return domain.Vacation{}, errNoVacations
	}
	cur, err := s.adminVacation(ctx, g, id)
	if err != nil {
		return domain.Vacation{}, err
	}
	if cur.Started(s.today(g)) && !domain.TruncateDay(from).Equal(cur.From) {
		return domain.Vacation{}, domain.ValidationError{Reason: "the vacation has started: its first day can't change"}
	}
	vac, err := s.guildVacation(ctx, v, g, cur.UserDiscordID, from, to)
	if err != nil {
		return domain.Vacation{}, err
	}
	// It stays one an admin set, even if this admin is the member.
	vac.ID, vac.ByAdmin = id, true
	saved, err := s.vacations.Change(ctx, vac, vac.SetByDiscordID != vac.UserDiscordID, s.today(g))
	saved.Username, saved.DisplayName = vac.Username, vac.DisplayName
	return saved, err
}

// DeleteGuildVacation removes a vacation set in this guild.
func (s *Service) DeleteGuildVacation(ctx context.Context, v domain.Viewer, guildID string, id int64) error {
	g, err := s.ViewerGuild(ctx, v, guildID, domain.AccessManage)
	if err != nil {
		return err
	}
	if s.vacations == nil {
		return errNoVacations
	}
	if _, err := s.adminVacation(ctx, g, id); err != nil {
		return err
	}
	return s.vacations.Delete(ctx, id, s.today(g))
}
