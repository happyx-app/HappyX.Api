package postgres

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/happyx-app/HappyX.Api/internal/domain"
	"github.com/happyx-app/HappyX.Api/internal/usecase"
)

// These tests need a real PostgreSQL. Set TEST_DATABASE_URL to run them, e.g.
// postgres://postgres:test@localhost:55432/happyx_test?sslmode=disable
func testService(t *testing.T, now time.Time) *usecase.Service {
	t.Helper()
	return testServiceClock(t, func() time.Time { return now })
}

// testClock is a test's clock that it can move, for example to answer a past day's survey:
// only today's and yesterday's can be answered.
type testClock struct{ now time.Time }

func (c *testClock) Now() time.Time { return c.now }

// answerOn records user's mood for day as if they answered that day, then puts the clock back.
func answerOn(t *testing.T, svc *usecase.Service, clock *testClock, guild, user string, day time.Time, mood domain.Mood) {
	t.Helper()
	back := clock.now
	clock.now = day.Add(12 * time.Hour)
	defer func() { clock.now = back }()
	if _, err := svc.RecordMood(context.Background(), usecase.RecordMoodInput{GuildID: guild, UserID: user, Mood: mood, Day: day}); err != nil {
		t.Fatal(err)
	}
}

func testServiceClock(t *testing.T, now usecase.Clock) *usecase.Service {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	reset(t, pool)
	return usecase.NewService(NewGuildRepo(pool), NewMemberRepo(pool), NewMoodRepo(pool), NewDispatchRepo(pool), NewKudosRepo(pool), NewGameRepo(pool), NewAccessRepo(pool), NewPrivacyRepo(pool), now).WithVacations(NewVacationRepo(pool)).WithTeamNotes(NewTeamNoteRepo(pool)).WithChannelPosts(NewChannelPostRepo(pool))
}

func reset(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `TRUNCATE guilds, guild_removals, guild_deletions, members, mood_entries, dispatches, kudos, game_rounds, game_answers, game_guesses, vacations RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
}

const (
	guildA = "100000000000000001"
	guildB = "100000000000000002"
	admin  = "300000000000000001"
	user1  = "200000000000000001"
	user2  = "200000000000000002"
	user3  = "200000000000000003"
)

func TestGuildLifecycle(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC))

	g, err := svc.RegisterGuild(ctx, usecase.RegisterGuildInput{DiscordID: guildA, Name: "A", AdminDiscordID: admin})
	if err != nil {
		t.Fatal(err)
	}
	if !g.Settings.Anonymous || !g.Active || g.Settings.WorkingDays != domain.MondayToFriday {
		t.Fatalf("new guild should be active, anonymous and work Monday to Friday: %+v", g)
	}

	off := false
	hour := 9
	sunToThu := domain.Weekdays(1<<time.Sunday | 1<<time.Monday | 1<<time.Tuesday | 1<<time.Wednesday | 1<<time.Thursday)
	if _, err := svc.UpdateGuildSettings(ctx, guildA, usecase.SettingsPatch{Anonymous: &off, SurveyHour: &hour, WorkingDays: &sunToThu}); err != nil {
		t.Fatal(err)
	}
	// Re-registering (e.g. bot restart) keeps settings.
	g, err = svc.RegisterGuild(ctx, usecase.RegisterGuildInput{DiscordID: guildA, Name: "A renamed", AdminDiscordID: admin})
	if err != nil {
		t.Fatal(err)
	}
	if g.Settings.Anonymous || g.Settings.SurveyHour != 9 || g.Settings.WorkingDays != sunToThu || g.Name != "A renamed" {
		t.Fatalf("settings lost on re-register: %+v", g)
	}

	if err := svc.RemoveGuild(ctx, guildA); err != nil {
		t.Fatal(err)
	}
	active, err := svc.ListActiveGuilds(ctx)
	if err != nil || len(active) != 0 {
		t.Fatalf("removed guild still active: %v %v", active, err)
	}
	if _, err := svc.UpsertMember(ctx, guildA, user1, "u1", "", nil, nil); !errors.Is(err, domain.ErrInactive) {
		t.Fatalf("join on inactive guild: want ErrInactive, got %v", err)
	}
}

func TestMoodUpsertOnePerDay(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC))
	mustRegister(t, svc, guildA)
	mustJoin(t, svc, guildA, user1)

	if _, err := svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guildA, UserID: user1, Mood: domain.MoodBad}); err != nil {
		t.Fatal(err)
	}
	e, err := svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guildA, UserID: user1, Mood: domain.MoodGood, Message: "better now"})
	if err != nil {
		t.Fatal(err)
	}
	if e.Mood != domain.MoodGood || e.Day != time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC) {
		t.Fatalf("unexpected entry: %+v", e)
	}
	r, err := svc.Report(ctx, guildA, e.Day, e.Day)
	if err != nil {
		t.Fatal(err)
	}
	if r.Responses != 1 || r.Distribution[domain.MoodBad] != 0 || !r.Withheld {
		t.Fatalf("second answer should replace the first: %+v", r)
	}
	if e, err := svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guildA, UserID: user1, Mood: domain.MoodGood, Message: "x"}); err != nil || e.Mood != domain.MoodGood {
		t.Fatalf("stored again: %+v %v", e, err)
	}

	future := time.Date(2026, 10, 23, 0, 0, 0, 0, time.UTC)
	if _, err := svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guildA, UserID: user1, Mood: domain.MoodGood, Day: future}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("future day: want ErrInvalid, got %v", err)
	}
	if _, err := svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guildA, UserID: user2, Mood: domain.MoodGood}); !errors.Is(err, domain.ErrNotAMember) {
		t.Fatalf("non member: want ErrNotAMember, got %v", err)
	}
}

// TestMoodOnlyTodayAndYesterday checks that a survey can be answered until the next one
// arrives, but an older one can't change a period already reported.
func TestMoodOnlyTodayAndYesterday(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC))
	mustRegister(t, svc, guildA)
	mustJoin(t, svc, guildA, user1)

	yesterday := time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC)
	if _, err := svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guildA, UserID: user1, Mood: domain.MoodGood, Day: yesterday}); err != nil {
		t.Fatalf("yesterday: %v", err)
	}
	before := yesterday.AddDate(0, 0, -1)
	if _, err := svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guildA, UserID: user1, Mood: domain.MoodGood, Day: before}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("two days ago: want ErrInvalid, got %v", err)
	}
}

// TestMoodChangeKeepsComment checks that changing the mood with KeepMessage leaves the
// day's comment, and that a new answer with KeepMessage starts without one.
func TestMoodChangeKeepsComment(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC))
	mustRegister(t, svc, guildA)
	mustJoin(t, svc, guildA, user1)

	e, err := svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guildA, UserID: user1, Mood: domain.MoodGood, KeepMessage: true})
	if err != nil || e.Message != "" {
		t.Fatalf("first answer: %+v %v", e, err)
	}
	if _, err := svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guildA, UserID: user1, Mood: domain.MoodGood, Message: "long meetings"}); err != nil {
		t.Fatal(err)
	}
	e, err = svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guildA, UserID: user1, Mood: domain.MoodBad, Message: "ignored", KeepMessage: true})
	if err != nil || e.Mood != domain.MoodBad || e.Message != "long meetings" {
		t.Fatalf("changed mood should keep the comment: %+v %v", e, err)
	}
	e, err = svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guildA, UserID: user1, Mood: domain.MoodBad})
	if err != nil || e.Message != "" {
		t.Fatalf("an empty message still removes the comment: %+v %v", e, err)
	}
}

// TestAnswersKeepTheirAnonymity checks that turning anonymity off only names answers given
// from the next day on, and that answers given while anonymous stay so.
func TestAnswersKeepTheirAnonymity(t *testing.T) {
	ctx := context.Background()
	clock := &testClock{now: time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)}
	svc := testServiceClock(t, clock.Now)
	mustRegister(t, svc, guildA)
	for _, u := range []string{user1, user2, user3} {
		mustJoin(t, svc, guildA, u)
	}
	thursday := time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC)
	friday := thursday.AddDate(0, 0, 1)

	record := func(user, msg string) domain.MoodEntry {
		t.Helper()
		e, err := svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guildA, UserID: user, Mood: domain.MoodGood, Message: msg})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	setAnonymous := func(v bool) domain.Guild {
		t.Helper()
		g, err := svc.UpdateGuildSettings(ctx, guildA, usecase.SettingsPatch{Anonymous: &v})
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	authors := func(day time.Time) map[string]string {
		t.Helper()
		r, err := svc.Report(ctx, guildA, day, day)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, m := range r.Messages {
			out[m.Message] = m.MemberDiscordID
		}
		return out
	}

	if e := record(user1, "before"); !e.Anonymous {
		t.Fatalf("answer in an anonymous guild not marked anonymous: %+v", e)
	}
	g := setAnonymous(false)
	if !g.Settings.NamedSince.Equal(friday) {
		t.Fatalf("names should start tomorrow, got %v", g.Settings.NamedSince)
	}
	// The rest of today's answers were asked for as anonymous, and stay so.
	if e := record(user2, "same day"); !e.Anonymous {
		t.Fatalf("answer given the day anonymity was turned off is named: %+v", e)
	}
	record(user3, "")

	clock.now = clock.now.AddDate(0, 0, 1)
	if e := record(user2, "after"); e.Anonymous {
		t.Fatalf("answer the next day marked anonymous: %+v", e)
	}
	record(user1, "")
	record(user3, "")
	if got := authors(thursday); got["before"] != "" || got["same day"] != "" {
		t.Fatalf("authors of the day anonymity was turned off = %v, want none", got)
	}
	if got := authors(friday); got["after"] != user2 {
		t.Fatalf("authors the next day = %v, want user2 named", got)
	}

	// Changing yesterday's answer keeps it anonymous: it was given as such.
	clock.now = clock.now.Add(time.Hour)
	if e, err := svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guildA, UserID: user1, Day: thursday, Mood: domain.MoodBad, Message: "before, edited"}); err != nil || !e.Anonymous {
		t.Fatalf("yesterday's answer edited after going public: %+v %v", e, err)
	}

	if g := setAnonymous(true); !g.Settings.NamedSince.IsZero() {
		t.Fatalf("anonymous again keeps a naming day: %v", g.Settings.NamedSince)
	}
	for msg, id := range authors(friday) {
		if id != "" {
			t.Fatalf("anonymous guild names the author of %q", msg)
		}
	}
}

// TestAnonymityThresholdSetting checks the per-server threshold and its bounds.
func TestAnonymityThresholdSetting(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC))
	mustRegister(t, svc, guildA)
	g, err := svc.GetGuild(ctx, guildA)
	if err != nil || g.Settings.AnonymityThreshold != 3 {
		t.Fatalf("default threshold %d, want 3", g.Settings.AnonymityThreshold)
	}
	five := 5
	g, err = svc.UpdateGuildSettings(ctx, guildA, usecase.SettingsPatch{AnonymityThreshold: &five})
	if err != nil || g.Settings.AnonymityThreshold != 5 {
		t.Fatalf("threshold 5: %+v %v", g.Settings, err)
	}
	for _, bad := range []int{0, 51} {
		if _, err := svc.UpdateGuildSettings(ctx, guildA, usecase.SettingsPatch{AnonymityThreshold: &bad}); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("threshold %d: want ErrInvalid, got %v", bad, err)
		}
	}

	// Three people answer under a threshold of 5. Lowering it to 3 doesn't show their day.
	for _, u := range []string{user1, user2, user3} {
		mustJoin(t, svc, guildA, u)
		if _, err := svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guildA, UserID: u, Mood: domain.MoodGood}); err != nil {
			t.Fatal(err)
		}
	}
	three := 3
	if _, err := svc.UpdateGuildSettings(ctx, guildA, usecase.SettingsPatch{AnonymityThreshold: &three}); err != nil {
		t.Fatal(err)
	}
	day := domain.TruncateDay(time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC))
	if r, err := svc.Report(ctx, guildA, day, day); err != nil || !r.Withheld || !r.Days[0].Withheld {
		t.Fatalf("a day answered under a threshold of 5 shows after lowering it: %+v %v", r, err)
	}
	// Changing an answer after lowering it keeps the higher threshold.
	if _, err := svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guildA, UserID: user1, Mood: domain.MoodBad}); err != nil {
		t.Fatal(err)
	}
	if r, err := svc.Report(ctx, guildA, day, day); err != nil || !r.Days[0].Withheld || r.Days[0].AnonymityThreshold != 5 {
		t.Fatalf("a changed answer takes the lower threshold: %+v %v", r, err)
	}
	// Down to 1, the minimum: the day answered under 5 still shows only counts.
	one := 1
	if g, err := svc.UpdateGuildSettings(ctx, guildA, usecase.SettingsPatch{AnonymityThreshold: &one}); err != nil || g.Settings.AnonymityThreshold != 1 {
		t.Fatalf("threshold 1: %+v %v", g.Settings, err)
	}
	if r, err := svc.Report(ctx, guildA, day, day); err != nil || !r.Days[0].Withheld || r.Days[0].AnonymityThreshold != 5 {
		t.Fatalf("a day answered under 5 shows at 1: %+v %v", r, err)
	}
}

// TestGuildIsolation checks that the same Discord user in two servers has two separate
// histories, and that one guild's data never shows up in another's.
func TestGuildIsolation(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	svc := testService(t, now)
	mustRegister(t, svc, guildA)
	mustRegister(t, svc, guildB)
	mustJoin(t, svc, guildA, user1)
	mustJoin(t, svc, guildB, user1)
	mustJoin(t, svc, guildA, user2)
	mustJoin(t, svc, guildA, user3)

	record := func(guild, user string, m domain.Mood) {
		t.Helper()
		if _, err := svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guild, UserID: user, Mood: m, Message: guild}); err != nil {
			t.Fatal(err)
		}
	}
	record(guildA, user1, domain.MoodGreat)
	record(guildA, user2, domain.MoodGreat)
	record(guildA, user3, domain.MoodGreat)
	record(guildB, user1, domain.MoodAwful)

	day := domain.TruncateDay(now)
	ra, err := svc.Report(ctx, guildA, day, day)
	if err != nil {
		t.Fatal(err)
	}
	rb, err := svc.Report(ctx, guildB, day, day)
	if err != nil {
		t.Fatal(err)
	}
	if ra.Responses != 3 || ra.Average != 5 {
		t.Fatalf("guild A report mixed data: %+v", ra)
	}
	for _, m := range ra.Messages {
		if m.Message != guildA {
			t.Fatalf("guild A report contains another guild's message: %+v", m)
		}
	}
	if rb.Responses != 1 || !rb.Withheld {
		t.Fatalf("guild B report mixed data: %+v", rb)
	}

	membersB, err := svc.ListMembers(ctx, guildB, usecase.MembersAll)
	if err != nil || len(membersB) != 1 {
		t.Fatalf("guild B should have 1 member, got %v %v", membersB, err)
	}
	// user2 is only in guild A; it cannot answer in guild B.
	if _, err := svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guildB, UserID: user2, Mood: domain.MoodGood}); !errors.Is(err, domain.ErrNotAMember) {
		t.Fatalf("cross-guild answer: want ErrNotAMember, got %v", err)
	}
	// Leaving guild A does not affect membership in guild B.
	if err := svc.LeaveMember(ctx, guildA, user1, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guildB, UserID: user1, Mood: domain.MoodGood}); err != nil {
		t.Fatalf("user should still be a member of guild B: %v", err)
	}
}

// TestKudosIsolation checks kudos stay in their guild and can't link members across guilds.
func TestKudosIsolation(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	svc := testService(t, now)
	mustRegister(t, svc, guildA)
	mustRegister(t, svc, guildB)
	mustJoin(t, svc, guildA, user1)
	mustJoin(t, svc, guildA, user2)
	mustJoin(t, svc, guildB, user1)

	give := func(guild, from, to string) error {
		_, err := svc.GiveKudos(ctx, usecase.GiveKudosInput{GuildID: guild, FromUserID: from, ToUserID: to, Message: "gracias " + guild})
		return err
	}
	if err := give(guildA, user1, user2); err != nil {
		t.Fatal(err)
	}
	// user2 is only in guild A.
	if err := give(guildB, user1, user2); !errors.Is(err, domain.ErrNotAMember) {
		t.Fatalf("cross-guild kudos: want ErrNotAMember, got %v", err)
	}
	// Pausing the survey doesn't stop anyone from getting kudos.
	if err := svc.LeaveMember(ctx, guildA, user2, false); err != nil {
		t.Fatal(err)
	}
	if err := give(guildA, user1, user2); err != nil {
		t.Fatalf("kudos to a paused member: %v", err)
	}

	day := domain.TruncateDay(now)
	ra, err := svc.Report(ctx, guildA, day, day)
	if err != nil {
		t.Fatal(err)
	}
	rb, err := svc.Report(ctx, guildB, day, day)
	if err != nil {
		t.Fatal(err)
	}
	if ra.Kudos.Count != 2 || ra.Kudos.Highlights[0].ReceiverUsername != "user2" || ra.Kudos.Highlights[0].Message != "gracias "+guildA {
		t.Fatalf("guild A kudos: %+v", ra.Kudos)
	}
	if rb.Kudos.Count != 0 {
		t.Fatalf("guild B report shows another guild's kudos: %+v", rb.Kudos)
	}
}

func mustRegister(t *testing.T, svc *usecase.Service, guild string) {
	t.Helper()
	if _, err := svc.RegisterGuild(context.Background(), usecase.RegisterGuildInput{DiscordID: guild, Name: "g" + guild[len(guild)-1:], AdminDiscordID: admin}); err != nil {
		t.Fatal(err)
	}
}

// mustStartSurvey turns on the survey, which a guild the bot just joined has off.
func mustStartSurvey(t *testing.T, svc *usecase.Service, guild string) {
	t.Helper()
	on := true
	if _, err := svc.UpdateGuildSettings(context.Background(), guild, usecase.SettingsPatch{SurveyEnabled: &on}); err != nil {
		t.Fatal(err)
	}
}

func mustJoin(t *testing.T, svc *usecase.Service, guild, user string) {
	t.Helper()
	if _, err := svc.UpsertMember(context.Background(), guild, user, "user"+user[len(user)-1:], "", nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestSyncMembers(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC))
	mustRegister(t, svc, guildA)
	mustRegister(t, svc, guildB)
	mustJoin(t, svc, guildA, user1)
	if err := svc.LeaveMember(ctx, guildA, user1, false); err != nil {
		t.Fatal(err)
	}
	role := "400000000000000001"
	err := svc.SyncMembers(ctx, guildA, []domain.Member{
		{DiscordID: user1, Username: "renamed", RoleIDs: []string{role}},
		{DiscordID: user2, Username: "old"},
		{DiscordID: user2, Username: "new"}, // listed twice: the last one wins
	})
	if err != nil {
		t.Fatal(err)
	}
	m, err := svc.UpsertMember(ctx, guildA, user1, "renamed", "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.Active || len(m.RoleIDs) != 1 || m.RoleIDs[0] != role {
		t.Fatalf("sync should set the roles and keep the opt-out: %+v", m)
	}
	active, err := svc.ListMembers(ctx, guildA, usecase.MembersAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].DiscordID != user2 || active[0].Username != "new" {
		t.Fatalf("new members are opted in: %+v", active)
	}
	if other, _ := svc.ListMembers(ctx, guildB, usecase.MembersAll); len(other) != 0 {
		t.Fatalf("another guild got members: %+v", other)
	}
	if err := svc.SyncMembers(ctx, guildA, []domain.Member{{DiscordID: "nope"}}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("bad ID: want ErrInvalid, got %v", err)
	}
}

func TestClaimDispatchOnce(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC))
	mustRegister(t, svc, guildA)
	mustRegister(t, svc, guildB)
	day := time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC)

	claim := func(guild string, kind domain.DispatchKind) bool {
		t.Helper()
		ok, err := svc.ClaimDispatch(ctx, guild, kind, day)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	for _, kind := range []domain.DispatchKind{domain.DispatchSurvey, domain.DispatchGame, domain.DispatchGameGuess} {
		if claim(guildA, kind) {
			t.Fatalf("%s claimed before the survey was started", kind)
		}
	}
	mustStartSurvey(t, svc, guildA)
	mustStartSurvey(t, svc, guildB)
	if !claim(guildA, domain.DispatchSurvey) {
		t.Fatal("first claim should succeed")
	}
	if claim(guildA, domain.DispatchSurvey) {
		t.Fatal("second claim for the same day should fail")
	}
	if !claim(guildA, domain.DispatchReport) || !claim(guildB, domain.DispatchSurvey) {
		t.Fatal("claims for another kind or guild are independent")
	}
	if _, err := svc.ClaimDispatch(ctx, guildA, "spam", day); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("bad kind: want ErrInvalid, got %v", err)
	}
}

func TestReleasedDispatchRetries(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC))
	mustRegister(t, svc, guildA)
	mustStartSurvey(t, svc, guildA)
	day := time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC)

	claim := func() bool {
		t.Helper()
		ok, err := svc.ClaimDispatch(ctx, guildA, domain.DispatchSurvey, day)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	release := func() error { return svc.ReleaseDispatch(ctx, guildA, domain.DispatchSurvey, day) }

	if !errors.Is(release(), domain.ErrNotFound) {
		t.Fatal("releasing an unclaimed dispatch should be not found")
	}
	for i := 1; i <= domain.MaxDispatchAttempts; i++ {
		if !claim() {
			t.Fatalf("try %d should be claimed", i)
		}
		if claim() {
			t.Fatalf("try %d: a held claim can't be taken again", i)
		}
		if err := svc.FinishDispatch(ctx, guildA, domain.DispatchSurvey, day, 2, 2, 1); err != nil {
			t.Fatal(err)
		}
		if err := release(); err != nil {
			t.Fatalf("try %d: %v", i, err)
		}
		if !errors.Is(release(), domain.ErrNotFound) {
			t.Fatalf("try %d: releasing twice should be not found", i)
		}
	}
	if claim() {
		t.Fatalf("after %d tries the dispatch should stay given up", domain.MaxDispatchAttempts)
	}
}

func TestSyncKeepsOptOut(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC))
	mustRegister(t, svc, guildA)
	mustJoin(t, svc, guildA, user1)
	if err := svc.LeaveMember(ctx, guildA, user1, false); err != nil {
		t.Fatal(err)
	}
	// A member list sync (active nil) must not re-subscribe them.
	m, err := svc.UpsertMember(ctx, guildA, user1, "renamed", "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.Active || m.Username != "renamed" {
		t.Fatalf("sync should update the name but keep the opt-out: %+v", m)
	}
	yes := true
	if m, err = svc.UpsertMember(ctx, guildA, user1, "renamed", "", &yes, nil); err != nil || !m.Active {
		t.Fatalf("explicit opt-in should reactivate: %+v %v", m, err)
	}
}

// Lowering the threshold counts from the next day: today's survey went out under the higher
// one, so answers to it (and to yesterday's, still open) keep that one. Raising counts at once.
func TestLoweringThresholdCountsFromTomorrow(t *testing.T) {
	ctx := context.Background()
	clock := &testClock{now: time.Date(2026, 10, 22, 14, 0, 0, 0, time.UTC)} // Thursday, after the survey
	svc := testServiceClock(t, clock.Now)
	mustRegister(t, svc, guildA)
	mustJoin(t, svc, guildA, user1)
	mustJoin(t, svc, guildA, user2)
	one := 1
	g, err := svc.UpdateGuildSettings(ctx, guildA, usecase.SettingsPatch{AnonymityThreshold: &one})
	if err != nil || g.Settings.AnonymityThreshold != 1 || g.Settings.ThresholdBefore != 3 ||
		!g.Settings.ThresholdSince.Equal(day("2026-10-23")) {
		t.Fatalf("lowered: %+v %v", g.Settings, err)
	}
	answer := func(u string, d string) {
		t.Helper()
		if _, err := svc.RecordMood(ctx, usecase.RecordMoodInput{GuildID: guildA, UserID: u, Mood: domain.MoodGood, Message: "hola", Day: day(d)}); err != nil {
			t.Fatal(err)
		}
	}
	answer(user1, "2026-10-22")
	if r, err := svc.Report(ctx, guildA, day("2026-10-22"), day("2026-10-22")); err != nil || !r.Withheld || r.Days[0].AnonymityThreshold != 3 {
		t.Fatalf("today's survey went out under 3: %+v %v", r, err)
	}
	// The next day the lower one counts, but yesterday's card still keeps 3.
	clock.now = time.Date(2026, 10, 23, 14, 0, 0, 0, time.UTC)
	answer(user1, "2026-10-23")
	answer(user2, "2026-10-22")
	r, err := svc.Report(ctx, guildA, day("2026-10-22"), day("2026-10-23"))
	if err != nil || !r.Days[0].Withheld || r.Days[0].AnonymityThreshold != 3 || r.Days[1].Withheld || len(r.Messages) != 1 {
		t.Fatalf("from the day after: %+v %v", r, err)
	}
	// Raising counts at once and ends the pending lowering.
	clock.now = time.Date(2026, 10, 22, 15, 0, 0, 0, time.UTC)
	if _, err := svc.UpdateGuildSettings(ctx, guildA, usecase.SettingsPatch{AnonymityThreshold: &one}); err != nil {
		t.Fatal(err)
	}
	four := 4
	if g, err := svc.UpdateGuildSettings(ctx, guildA, usecase.SettingsPatch{AnonymityThreshold: &four}); err != nil || !g.Settings.ThresholdSince.IsZero() || g.Settings.ThresholdBefore != 0 {
		t.Fatalf("raised: %+v %v", g.Settings, err)
	}
}
