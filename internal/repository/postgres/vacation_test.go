package postgres

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/happyx-app/HappyX.Api/internal/domain"
	"github.com/happyx-app/HappyX.Api/internal/usecase"
)

func day(s string) time.Time {
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return d
}

func recipients(t *testing.T, svc *usecase.Service, guild string, purpose usecase.MembersFor) map[string]bool {
	t.Helper()
	ms, err := svc.ListMembers(context.Background(), guild, purpose)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, m := range ms {
		out[m.DiscordID] = true
	}
	return out
}

// everywhere is a vacation in every server, as the person fills it in.
func everywhere(from, to string) usecase.VacationInput {
	return usecase.VacationInput{From: day(from), To: day(to), Everywhere: true}
}

// in is a vacation in some servers only.
func in(from, to string, guilds ...string) usecase.VacationInput {
	return usecase.VacationInput{From: day(from), To: day(to), GuildIDs: guilds}
}

// TestVacations checks who gets the survey on a vacation, that admins only touch the ones set in
// their server, and that the bot is told to DM the person once.
func TestVacations(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC) // a Friday
	svc := testService(t, now)
	mustRegister(t, svc, guildA)
	mustRegister(t, svc, guildB)
	for _, g := range []string{guildA, guildB} {
		mustJoin(t, svc, g, user1)
		mustJoin(t, svc, g, user2)
	}
	me := domain.Viewer{DiscordID: user1}
	owner := domain.Viewer{DiscordID: admin}

	// Their own vacation, from the web, covers every server.
	first, err := svc.AddMyVacation(ctx, me, everywhere("2026-11-06", "2026-11-10"))
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range []string{guildA, guildB} {
		for _, p := range []usecase.MembersFor{usecase.MembersSurvey, usecase.MembersGame} {
			if r := recipients(t, svc, g, p); r[user1] || !r[user2] {
				t.Fatalf("%s %s on vacation: %v", g, p, r)
			}
		}
		if r := recipients(t, svc, g, usecase.MembersAll); !r[user1] {
			t.Fatalf("vacation took them off the member list: %v", r)
		}
	}
	h, err := svc.GuildHealth(ctx, mustGuild(t, svc, guildA))
	if err != nil || h.Audience != 1 || h.OnVacation != 1 {
		t.Fatalf("health: %+v %v", h, err)
	}
	// A second one, later and in guild B only, with a note; they don't replace each other.
	second, err := svc.AddMyVacation(ctx, me, usecase.VacationInput{From: day("2026-12-01"), To: day("2026-12-04"), GuildIDs: []string{guildB, guildB}, Note: "  Curso de formación "})
	if err != nil || second.Everywhere || len(second.Guilds) != 1 || second.Guilds[0].DiscordID != guildB || second.Guilds[0].Name != "g2" || second.Note != "Curso de formación" {
		t.Fatalf("second vacation: %+v %v", second, err)
	}
	if vs, _ := svc.MyVacations(ctx, me); len(vs) != 2 || vs[0].ID != first.ID || vs[1].ID != second.ID {
		t.Fatalf("own vacations: %+v", vs)
	}
	// Changing one moves its dates; the other stays.
	if _, err := svc.ChangeMyVacation(ctx, me, first.ID, everywhere("2026-11-09", "2026-11-10")); err != nil {
		t.Fatal(err)
	}
	if r := recipients(t, svc, guildA, usecase.MembersSurvey); !r[user1] {
		t.Fatal("old dates still apply")
	}
	if _, err := svc.AddMyVacation(ctx, me, everywhere("2026-11-01", "2026-11-04")); err == nil {
		t.Fatal("a vacation that already ended was accepted")
	}
	for name, bad := range map[string]usecase.VacationInput{
		"no server":           {From: day("2026-11-20"), To: day("2026-11-20")},
		"everywhere and some": {From: day("2026-11-20"), To: day("2026-11-20"), Everywhere: true, GuildIDs: []string{guildA}},
		"long note":           {From: day("2026-11-20"), To: day("2026-11-20"), Everywhere: true, Note: strings.Repeat("a", 81)},
		"two lines":           {From: day("2026-11-20"), To: day("2026-11-20"), Everywhere: true, Note: "a\nb"},
	} {
		var ve domain.ValidationError
		if _, err := svc.AddMyVacation(ctx, me, bad); !errors.As(err, &ve) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	// Only servers they are in.
	if _, err := svc.AddMyVacation(ctx, me, in("2026-11-20", "2026-11-20", "100000000000000009")); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("a server they aren't in: %v", err)
	}
	// Someone else's can't be changed or removed.
	other := domain.Viewer{DiscordID: user2}
	if _, err := svc.ChangeMyVacation(ctx, other, second.ID, everywhere("2026-12-01", "2026-12-02")); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("changed someone else's: %v", err)
	}
	if err := svc.DeleteMyVacation(ctx, other, second.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("removed someone else's: %v", err)
	}

	// An admin sets one for user2 in guild A only, and the bot gets a notice for it.
	set, err := svc.AddGuildVacation(ctx, owner, guildA, user2, day("2026-11-06"), day("2026-11-06"))
	if err != nil || !set.ByAdmin || set.Username == "" {
		t.Fatalf("admin sets: %+v %v", set, err)
	}
	if r := recipients(t, svc, guildA, usecase.MembersSurvey); r[user2] {
		t.Fatal("admin-set vacation ignored")
	}
	if r := recipients(t, svc, guildB, usecase.MembersSurvey); !r[user2] {
		t.Fatal("admin-set vacation leaked to another server")
	}
	if _, err := svc.AddGuildVacation(ctx, me, guildA, user2, day("2026-11-06"), day("2026-11-06")); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("a member without access set a vacation: %v", err)
	}
	// Guild A's card lists the ones that apply there: user1's in every server, user2's set here,
	// not user1's in guild B only.
	gv, err := svc.ListGuildVacations(ctx, owner, guildA)
	if err != nil || len(gv.Vacations) != 2 || len(gv.Members) != 2 {
		t.Fatalf("guild vacations: %+v %v", gv, err)
	}
	if v := gv.Vacations[0]; v.UserDiscordID != user2 || !v.ByAdmin || v.Username == "" {
		t.Fatalf("first vacation should be user2's, set here: %+v", v)
	}
	if gv, _ := svc.ListGuildVacations(ctx, owner, guildB); len(gv.Vacations) != 2 || gv.Vacations[1].Note != "Curso de formación" || len(gv.Vacations[1].Guilds) != 1 {
		t.Fatalf("guild B sees its own and the note: %+v", gv.Vacations)
	}
	notices, err := svc.VacationNotices(ctx)
	if err != nil || len(notices) != 1 || notices[0].UserDiscordID != user2 || notices[0].SetByDiscordID != admin || notices[0].Guilds[0].DiscordID != guildA || notices[0].NoticeChanged {
		t.Fatalf("notices: %+v %v", notices, err)
	}
	if err := svc.DoneVacationNotice(ctx, notices[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.DoneVacationNotice(ctx, notices[0].ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("notice done twice: %v", err)
	}
	// Changing it tells the member again.
	if _, err := svc.ChangeGuildVacation(ctx, owner, guildA, set.ID, day("2026-11-06"), day("2026-11-09")); err != nil {
		t.Fatal(err)
	}
	if notices, _ := svc.VacationNotices(ctx); len(notices) != 1 || !notices[0].To.Equal(day("2026-11-09")) || !notices[0].NoticeChanged {
		t.Fatalf("notice after a change: %+v", notices)
	}
	if err := svc.DoneVacationNotice(ctx, notices[0].ID); err != nil {
		t.Fatal(err)
	}
	// Admins can't change or remove someone's own vacation, nor one set in another server.
	if err := svc.DeleteGuildVacation(ctx, owner, guildA, first.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("admin removed an own vacation: %v", err)
	}
	if _, err := svc.ChangeGuildVacation(ctx, owner, guildA, first.ID, day("2026-11-09"), day("2026-11-09")); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("admin changed an own vacation: %v", err)
	}
	if err := svc.DeleteGuildVacation(ctx, owner, guildB, set.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("admin of B removed one set in A: %v", err)
	}
	// An admin can't change the person's own, and the person can remove the one an admin set.
	if _, err := svc.ChangeMyVacation(ctx, other, set.ID, everywhere("2026-11-06", "2026-11-06")); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("the person changed one an admin set: %v", err)
	}
	if err := svc.DeleteMyVacation(ctx, other, set.ID); err != nil {
		t.Fatal(err)
	}
	if r := recipients(t, svc, guildA, usecase.MembersSurvey); !r[user2] {
		t.Fatal("removed vacation still applies")
	}

	// /happyx vacation from the bot.
	if _, err := svc.AddUserVacation(ctx, user2, everywhere("2026-11-06", "2026-11-07")); err != nil {
		t.Fatal(err)
	}
	if vs, err := svc.MemberVacations(ctx, guildA, user2); err != nil || len(vs) != 1 {
		t.Fatalf("own vacation from the bot should apply everywhere: %+v %v", vs, err)
	}

	// Erasing someone's data takes their vacations.
	if err := svc.EraseMyData(ctx, domain.Viewer{DiscordID: user1, Username: "user1"}, "user1"); err != nil {
		t.Fatal(err)
	}
	if vs, _ := svc.MyVacations(ctx, me); len(vs) != 0 {
		t.Fatalf("erase kept vacations: %+v", vs)
	}
}

// Two of the person's own can't share a day in the same server, and one person has at most
// domain.MaxUpcomingVacations of each kind. One an admin set may overlap their own.
func TestVacationOverlapsAndLimit(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC))
	mustRegister(t, svc, guildA)
	mustRegister(t, svc, guildB)
	for _, g := range []string{guildA, guildB} {
		mustJoin(t, svc, g, user1)
	}
	me := domain.Viewer{DiscordID: user1}
	christmas, err := svc.AddMyVacation(ctx, me, everywhere("2026-12-22", "2027-01-06"))
	if err != nil {
		t.Fatal(err)
	}
	var overlap domain.VacationOverlapError
	if _, err := svc.AddMyVacation(ctx, me, in("2027-01-04", "2027-01-08", guildA)); !errors.As(err, &overlap) || overlap.With.ID != christmas.ID {
		t.Fatalf("overlap: %v", err)
	}
	// Right after it is fine, and so are two in different servers on the same days.
	if _, err := svc.AddMyVacation(ctx, me, in("2027-01-07", "2027-01-08", guildA)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddMyVacation(ctx, me, in("2027-01-07", "2027-01-08", guildB)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddMyVacation(ctx, me, in("2027-01-08", "2027-01-08", guildA, guildB)); !errors.As(err, &overlap) {
		t.Fatalf("overlap in one of two servers: %v", err)
	}
	// Changing one checks the others, not itself.
	if _, err := svc.ChangeMyVacation(ctx, me, christmas.ID, everywhere("2026-12-20", "2027-01-06")); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ChangeMyVacation(ctx, me, christmas.ID, everywhere("2026-12-20", "2027-01-07")); !errors.As(err, &overlap) {
		t.Fatalf("a change that overlaps: %v", err)
	}
	// An admin's may overlap theirs.
	if _, err := svc.AddGuildVacation(ctx, domain.Viewer{DiscordID: admin}, guildA, user1, day("2026-12-22"), day("2026-12-23")); err != nil {
		t.Fatal(err)
	}
	// Up to ten of their own.
	for n := 0; n < 7; n++ {
		d := day("2027-02-01").AddDate(0, 0, 2*n).Format("2006-01-02")
		if _, err := svc.AddMyVacation(ctx, me, everywhere(d, d)); err != nil {
			t.Fatal(n, err)
		}
	}
	if _, err := svc.AddMyVacation(ctx, me, everywhere("2027-03-01", "2027-03-01")); !errors.Is(err, domain.ErrTooManyVacations) {
		t.Fatalf("eleventh: %v", err)
	}

	// Requests at the same time can't both get in.
	svc2 := testService(t, time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC))
	mustRegister(t, svc2, guildA)
	mustJoin(t, svc2, guildA, user1)
	errs := make(chan error, 8)
	for n := 0; n < 8; n++ {
		go func() {
			_, err := svc2.AddMyVacation(ctx, me, everywhere("2026-12-01", "2026-12-02"))
			errs <- err
		}()
	}
	ok := 0
	for n := 0; n < 8; n++ {
		if err := <-errs; err == nil {
			ok++
		} else if !errors.As(err, &overlap) {
			t.Fatal(err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d overlapping vacations saved at the same time", ok)
	}
}

// Once a vacation started, its first day and its servers stay. A vacation in a server the person
// left no longer shows, and one whose servers were deleted is deleted.
func TestVacationStartedAndServersGone(t *testing.T) {
	ctx := context.Background()
	clock := &testClock{now: time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)}
	svc := testServiceClock(t, clock.Now)
	mustRegister(t, svc, guildA)
	mustRegister(t, svc, guildB)
	for _, g := range []string{guildA, guildB} {
		mustJoin(t, svc, g, user1)
	}
	me := domain.Viewer{DiscordID: user1}
	v, err := svc.AddMyVacation(ctx, me, in("2026-11-09", "2026-11-13", guildA))
	if err != nil {
		t.Fatal(err)
	}
	clock.now = time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	if _, err := svc.ChangeMyVacation(ctx, me, v.ID, in("2026-11-10", "2026-11-13", guildA)); err == nil {
		t.Fatal("moved the first day of a started vacation")
	}
	// Its servers stay, whatever is sent; the last day and the note change.
	got, err := svc.ChangeMyVacation(ctx, me, v.ID, usecase.VacationInput{From: day("2026-11-09"), To: day("2026-11-12"), Everywhere: true, Note: "vuelvo antes"})
	if err != nil || got.Everywhere || len(got.Guilds) != 1 || !got.To.Equal(day("2026-11-12")) || got.Note != "vuelvo antes" {
		t.Fatalf("change a started one: %+v %v", got, err)
	}
	// Removing it keeps the days gone.
	if err := svc.DeleteMyVacation(ctx, me, v.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteMyVacation(ctx, me, v.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("removed twice: %v", err)
	}
	hist, err := NewVacationRepo(pgPool(t)).History(ctx, user1, day("2026-11-01"))
	if err != nil || len(hist) != 1 || !hist[0].To.Equal(day("2026-11-09")) || !hist[0].AppliesIn(guildA) || hist[0].AppliesIn(guildB) {
		t.Fatalf("history: %+v %v", hist, err)
	}

	// Left guild B: the one only there isn't listed; one in both shows guild A only.
	onlyB, err := svc.AddMyVacation(ctx, me, in("2026-12-01", "2026-12-02", guildB))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddMyVacation(ctx, me, in("2026-12-03", "2026-12-04", guildA, guildB)); err != nil {
		t.Fatal(err)
	}
	if err := svc.LeaveMember(ctx, guildB, user1, true); err != nil {
		t.Fatal(err)
	}
	vs, err := svc.MyVacations(ctx, me)
	if err != nil || len(vs) != 1 || len(vs[0].Guilds) != 1 || vs[0].Guilds[0].DiscordID != guildA {
		t.Fatalf("after leaving B: %+v %v", vs, err)
	}
	// Guild B deleted from HappyX: the vacation only there goes with the nightly clean-up.
	if _, err := pgPool(t).Exec(ctx, `DELETE FROM guilds WHERE discord_id = $1`, guildB); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.DeleteOldVacations(ctx); err != nil || n != 1 {
		t.Fatalf("clean-up: %d %v", n, err)
	}
	if _, err := NewVacationRepo(pgPool(t)).Get(ctx, onlyB.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("vacation without servers kept: %v", err)
	}
}

// A vacation keeps the streak going, in the database and on the person's own page alike.
func TestVacationKeepsStreak(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC) // a Friday
	clock := &testClock{now: now}
	svc := testServiceClock(t, clock.Now)
	mustRegister(t, svc, guildA)
	mustJoin(t, svc, guildA, user1)
	for _, d := range []string{"2026-10-26", "2026-10-27", "2026-11-05", "2026-11-06"} {
		answerOn(t, svc, clock, guildA, user1, day(d), domain.MoodGood)
	}
	streak := func() (db, page int) {
		got, err := svc.MemberStreaks(ctx, guildA)
		if err != nil {
			t.Fatal(err)
		}
		evs, err := svc.Evolution(ctx, domain.Viewer{DiscordID: user1}, day("2026-10-01"), day("2026-11-06"))
		if err != nil || len(evs) != 1 {
			t.Fatalf("evolution: %+v %v", evs, err)
		}
		return got[user1], evs[0].Streak
	}
	if db, page := streak(); db != 2 || page != 2 {
		t.Fatalf("without vacation: %d %d", db, page)
	}
	// Set a vacation that already ended straight in the table: the API refuses to set those.
	if _, err := NewVacationRepo(pgPool(t)).Add(ctx, domain.Vacation{UserDiscordID: user1, Everywhere: true, From: day("2026-10-28"), To: day("2026-11-04"), SetByDiscordID: user1}, false, day("2026-11-05")); err != nil {
		t.Fatal(err)
	}
	if db, page := streak(); db != 4 || page != 4 {
		t.Fatalf("with vacation: %d %d", db, page)
	}
	// It is kept while it can matter to a streak.
	if n, err := svc.DeleteOldVacations(ctx); err != nil || n != 0 {
		t.Fatalf("deleted a recent vacation: %d %v", n, err)
	}
}

func mustGuild(t *testing.T, svc *usecase.Service, id string) domain.Guild {
	t.Helper()
	g, err := svc.GetGuild(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// pgPool opens a pool on the test database without resetting it.
func pgPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, err := Connect(context.Background(), os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// Resuming ends the vacations that cover today, whoever set them, and leaves later ones alone.
// Until the bot records today's survey as sent, today is a working day again and the survey reaches
// the member; once it went out without them, today stays vacation so it doesn't count as a day not
// answered. What counts is the recorded send, not the survey hour.
func TestResumeEndsVacations(t *testing.T) {
	ctx := context.Background()
	clock := &testClock{now: time.Date(2026, 11, 6, 8, 0, 0, 0, time.UTC)} // Friday, 9:00 in Madrid; the survey goes at 13:00
	svc := testServiceClock(t, clock.Now)
	mustRegister(t, svc, guildA)
	mustStartSurvey(t, svc, guildA)
	mustJoin(t, svc, guildA, user2)
	owner := domain.Viewer{DiscordID: admin}
	set := func() {
		t.Helper()
		// Each round starts from scratch: the earlier rounds' vacations would overlap.
		if _, err := pgPool(t).Exec(ctx, `DELETE FROM vacations`); err != nil {
			t.Fatal(err)
		}
		if _, err := NewVacationRepo(pgPool(t)).Add(ctx, domain.Vacation{UserDiscordID: user2, Everywhere: true, From: day("2026-11-04"), To: day("2026-11-10"), SetByDiscordID: user2}, false, day("2026-11-04")); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.AddGuildVacation(ctx, owner, guildA, user2, day("2026-11-20"), day("2026-11-25")); err != nil {
			t.Fatal(err)
		}
	}
	sent := func(d time.Time) {
		t.Helper()
		if ok, err := svc.ClaimDispatch(ctx, guildA, domain.DispatchSurvey, d); err != nil || !ok {
			t.Fatalf("claim the survey: %v %v", ok, err)
		}
	}
	mine := func() []domain.Vacation {
		t.Helper()
		vs, err := svc.MyVacations(ctx, domain.Viewer{DiscordID: user2})
		if err != nil {
			t.Fatal(err)
		}
		return vs
	}

	// Before the survey: the vacation ends yesterday and today's survey reaches them.
	set()
	ended, err := svc.EndMemberVacations(ctx, guildA, user2)
	if err != nil || len(ended) != 1 || !ended[0].Everywhere || !ended[0].To.Equal(day("2026-11-10")) {
		t.Fatalf("resume during a vacation: %+v %v", ended, err)
	}
	if r := recipients(t, svc, guildA, usecase.MembersSurvey); !r[user2] {
		t.Fatal("back from vacation but no survey today")
	}
	if vs := mine(); len(vs) != 2 || !vs[0].To.Equal(day("2026-11-05")) || !vs[1].From.Equal(day("2026-11-20")) {
		t.Fatalf("after resume: %+v", vs)
	}
	if ended, err := svc.EndMemberVacations(ctx, guildA, user2); err != nil || len(ended) != 0 {
		t.Fatalf("nothing to end: %+v %v", ended, err)
	}

	// Past the survey hour but not sent yet (late, or given back after reaching nobody): the survey
	// can still reach them, so the vacation ends yesterday.
	clock.now = time.Date(2026, 11, 6, 17, 0, 0, 0, time.UTC) // 18:00 in Madrid
	set()
	if ended, err := svc.EndMemberVacations(ctx, guildA, user2); err != nil || len(ended) != 1 {
		t.Fatalf("resume before the late survey: %+v %v", ended, err)
	}
	if vs := mine(); len(vs) != 2 || !vs[0].To.Equal(day("2026-11-05")) {
		t.Fatalf("after resuming before the late survey: %+v", vs)
	}

	// After the survey went out: today stays vacation, the rest of it ends.
	sent(day("2026-11-06"))
	set()
	if ended, err := svc.EndMemberVacations(ctx, guildA, user2); err != nil || len(ended) != 1 {
		t.Fatalf("resume after the survey: %+v %v", ended, err)
	}
	if vs := mine(); len(vs) != 2 || !vs[0].To.Equal(day("2026-11-06")) || !vs[1].From.Equal(day("2026-11-20")) {
		t.Fatalf("after resuming in the evening, today stays vacation: %+v", vs)
	}

	// One starting today: removed before the survey, kept for today after it.
	clock.now = time.Date(2026, 11, 9, 8, 0, 0, 0, time.UTC) // Monday morning
	if _, err := svc.AddUserVacation(ctx, user2, everywhere("2026-11-09", "2026-11-12")); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.EndMemberVacations(ctx, guildA, user2); err != nil {
		t.Fatal(err)
	}
	if vs := mine(); len(vs) != 1 || !vs[0].From.Equal(day("2026-11-20")) {
		t.Fatalf("one starting today, resumed in the morning, is gone: %+v", vs)
	}
	sent(day("2026-11-09"))
	if _, err := svc.AddUserVacation(ctx, user2, everywhere("2026-11-09", "2026-11-12")); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.EndMemberVacations(ctx, guildA, user2); err != nil {
		t.Fatal(err)
	}
	if vs := mine(); len(vs) != 2 || !vs[0].From.Equal(day("2026-11-09")) || !vs[0].To.Equal(day("2026-11-09")) {
		t.Fatalf("one starting today, resumed in the evening, keeps today: %+v", vs)
	}
}

// «My evolution» gets the days the survey went out since the person joined, and their days off,
// removed ones included, while the vacations page only shows the current ones.
func TestEvolutionSurveyDaysAndVacationHistory(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC) // a Friday
	clock := &testClock{now: now}
	svc := testServiceClock(t, clock.Now)
	mustRegister(t, svc, guildA)
	mustJoin(t, svc, guildA, user1)
	pool := pgPool(t)
	// They joined on 1 October: the survey of 30 September wasn't theirs.
	if _, err := pool.Exec(ctx, `UPDATE members SET created_at = '2026-10-01 09:00+00' WHERE discord_id = $1`, user1); err != nil {
		t.Fatal(err)
	}
	dispatches := NewDispatchRepo(pool)
	for d, n := range map[string]int{"2026-09-30": 3, "2026-11-02": 3, "2026-11-03": 3, "2026-11-04": 0, "2026-11-05": 3} {
		if _, err := dispatches.Claim(ctx, guildA, domain.DispatchSurvey, day(d), 3); err != nil {
			t.Fatal(err)
		}
		if err := dispatches.Finish(ctx, guildA, domain.DispatchSurvey, day(d), n, 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	// A survey claimed but never finished didn't reach anyone yet.
	if _, err := dispatches.Claim(ctx, guildA, domain.DispatchSurvey, day("2026-11-06"), 3); err != nil {
		t.Fatal(err)
	}
	answerOn(t, svc, clock, guildA, user1, day("2026-11-05"), domain.MoodGood)

	// A vacation that started before the API's today, then removed: its days gone stay.
	vacations := NewVacationRepo(pool)
	started, err := vacations.Add(ctx, domain.Vacation{UserDiscordID: user1, Everywhere: true, From: day("2026-11-02"), To: day("2026-11-08"), SetByDiscordID: user1}, false, day("2026-11-01"))
	if err != nil {
		t.Fatal(err)
	}
	me := domain.Viewer{DiscordID: user1}
	if err := svc.DeleteMyVacation(ctx, me, started.ID); err != nil {
		t.Fatal(err)
	}
	later, err := svc.AddMyVacation(ctx, me, everywhere("2026-11-12", "2026-11-13"))
	if err != nil {
		t.Fatal(err)
	}
	if vs, err := svc.MyVacations(ctx, me); err != nil || len(vs) != 1 || !vs[0].From.Equal(day("2026-11-12")) {
		t.Fatalf("current vacations: %+v %v", vs, err)
	}

	evs, err := svc.Evolution(ctx, me, day("2026-09-28"), day("2026-11-06"))
	if err != nil || len(evs) != 1 {
		t.Fatalf("evolution: %+v %v", evs, err)
	}
	var got []string
	for _, d := range evs[0].SurveyDays {
		got = append(got, d.Format("2006-01-02"))
	}
	if want := []string{"2026-11-02", "2026-11-03", "2026-11-05"}; !equalStrings(got, want) {
		t.Fatalf("survey days: %v, want %v", got, want)
	}
	if vs := evs[0].Vacations; len(vs) != 1 || !vs[0].From.Equal(day("2026-11-02")) || !vs[0].To.Equal(day("2026-11-04")) {
		t.Fatalf("vacations: %+v", vs)
	}

	// Removing the current one keeps the history too, and it can't be removed twice.
	if err := svc.DeleteMyVacation(ctx, me, later.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteMyVacation(ctx, me, later.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	if vs, _ := svc.MyVacations(ctx, me); len(vs) != 0 {
		t.Fatalf("deleted vacation still listed: %+v", vs)
	}
	if evs, _ := svc.Evolution(ctx, me, day("2026-09-28"), day("2026-11-06")); len(evs) != 1 || len(evs[0].Vacations) != 1 {
		t.Fatalf("history lost: %+v", evs)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
