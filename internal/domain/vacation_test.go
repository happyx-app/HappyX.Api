package domain

import (
	"strings"
	"testing"
	"time"
)

func TestVacationValidate(t *testing.T) {
	today := day("2026-11-06")
	v := func(from, to string) Vacation {
		return Vacation{UserDiscordID: "200000000000000001", Everywhere: true, From: day(from), To: day(to)}
	}
	for _, tc := range []struct {
		v    Vacation
		want string // "" when valid
	}{
		{v("2026-11-06", "2026-11-06"), ""},
		{v("2026-11-01", "2026-11-10"), ""}, // already started: fine
		{v("2026-12-20", "2027-01-06"), ""},
		{v("2026-11-01", "2026-11-05"), "already ended"},
		{v("2026-11-10", "2026-11-09"), "before from"},
		{v("2026-11-06", "2027-02-04"), "at most 90 days"}, // 91 days
		{v("2027-11-07", "2027-11-08"), "days ahead"},
		{Vacation{UserDiscordID: "200000000000000001", Everywhere: true}, "required"},
		{Vacation{UserDiscordID: "x", Everywhere: true, From: today, To: today}, "snowflake"},
		{Vacation{UserDiscordID: "200000000000000001", From: today, To: today}, "at least one server"},
		{Vacation{UserDiscordID: "200000000000000001", Everywhere: true, Guilds: []VacationGuild{{DiscordID: "100000000000000001"}}, From: today, To: today}, "either everywhere"},
		{Vacation{UserDiscordID: "200000000000000001", Guilds: []VacationGuild{{DiscordID: "x"}}, From: today, To: today}, "snowflake"},
		{Vacation{UserDiscordID: "200000000000000001", ByAdmin: true, Everywhere: true, From: today, To: today}, "their server only"},
		{Vacation{UserDiscordID: "200000000000000001", Everywhere: true, Note: strings.Repeat("ñ", 80), From: today, To: today}, ""},
		{Vacation{UserDiscordID: "200000000000000001", Everywhere: true, Note: strings.Repeat("ñ", 81), From: today, To: today}, "at most 80"},
		{Vacation{UserDiscordID: "200000000000000001", Everywhere: true, Note: "a\tb", From: today, To: today}, "one line"},
	} {
		err := tc.v.Validate(today)
		if tc.want == "" && err != nil {
			t.Errorf("%v–%v: unexpected %v", tc.v.From, tc.v.To, err)
		}
		if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%v–%v: got %v, want %q", tc.v.From, tc.v.To, err, tc.want)
		}
	}
	if err := v("2026-11-06", "2027-02-03").Validate(today); err != nil {
		t.Fatalf("90 days refused: %v", err)
	}
}

func TestStreakSkipsVacations(t *testing.T) {
	g := Guild{DiscordID: "100000000000000001"} // Monday to Friday
	answered := map[time.Time]bool{day("2026-10-26"): true, day("2026-10-27"): true, day("2026-11-05"): true}
	off := Vacations{{From: day("2026-10-28"), To: day("2026-11-04")}}
	if n := Streak(g, answered, off, day("2026-11-05")); n != 3 {
		t.Fatalf("vacation broke the streak: got %d, want 3", n)
	}
	if n := Streak(g, answered, nil, day("2026-11-05")); n != 1 {
		t.Fatalf("without the vacation: got %d, want 1", n)
	}
}

func TestVacationOverlaps(t *testing.T) {
	const a, b = "100000000000000001", "100000000000000002"
	v := func(from, to string, guilds ...string) Vacation {
		out := Vacation{From: day(from), To: day(to), Everywhere: len(guilds) == 0}
		for _, g := range guilds {
			out.Guilds = append(out.Guilds, VacationGuild{DiscordID: g})
		}
		return out
	}
	for _, tc := range []struct {
		x, y Vacation
		want bool
	}{
		{v("2026-12-22", "2027-01-06"), v("2027-01-06", "2027-01-08", a), true},
		{v("2026-12-22", "2027-01-06"), v("2027-01-07", "2027-01-08", a), false},
		{v("2027-01-01", "2027-01-08", a), v("2027-01-02", "2027-01-03", b), false},
		{v("2027-01-01", "2027-01-08", a, b), v("2027-01-02", "2027-01-03", b), true},
		{v("2027-01-01", "2027-01-08", a), func() Vacation { o := v("2027-01-02", "2027-01-03", a); o.ByAdmin = true; return o }(), false},
	} {
		if got := tc.x.Overlaps(tc.y); got != tc.want || tc.y.Overlaps(tc.x) != tc.want {
			t.Errorf("%+v / %+v: got %v", tc.x, tc.y, got)
		}
	}
	started := v("2026-11-02", "2026-11-10", a)
	if !started.Started(day("2026-11-06")) || started.Started(day("2026-11-02")) {
		t.Fatal("started")
	}
}
