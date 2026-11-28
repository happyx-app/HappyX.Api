package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Vacation is a stretch of days, both included, when someone doesn't get the survey or the game.
// Those days don't count against their participation or their streak.
//
// A person sets their own, as many as they need: each in every server they are in (Everywhere),
// or only in some of them (Guilds). Someone who manages a server can set one for a member there,
// in case they forgot (ByAdmin): it is always in that one server, and the bot tells the member by
// DM. Both kinds apply together.
type Vacation struct {
	ID            int64
	UserDiscordID string
	// Everywhere is true when it applies in every server the person is in, also ones they join
	// later; otherwise it applies in Guilds.
	Everywhere bool
	Guilds     []VacationGuild
	ByAdmin    bool
	From, To   time.Time
	// Note is what the person tells the admins of the servers it applies in, «¡Vacaciones!».
	Note           string
	SetByDiscordID string
	// SetByName is how the admin who set it is shown in its server, for ByAdmin ones.
	SetByName string
	// Username and DisplayName are the member's, filled in when listing a server's vacations.
	Username    string
	DisplayName string
	// NoticeChanged is set on a pending notice when the admin changed one the person was already
	// told about.
	NoticeChanged bool
	CreatedAt     time.Time
}

// VacationGuild is one of the servers a vacation applies in.
type VacationGuild struct {
	DiscordID string
	Name      string
}

// MaxVacationDays is the longest vacation, counting both ends. A longer absence is what pausing
// the survey is for.
const MaxVacationDays = 90

// MaxVacationLead is how far ahead a vacation may start.
const MaxVacationLead = 365

// MaxUpcomingVacations is how many vacations of each kind a person can have that haven't ended:
// their own, and the ones admins set for them in each server.
const MaxUpcomingVacations = 10

// MaxVacationNote is the longest note, in characters.
const MaxVacationNote = 80

// VacationRetention is how long a vacation is kept after it ends. A streak is counted over that
// long, and the vacation's days must keep not breaking it.
const VacationRetention = 400

// ErrTooManyVacations is adding one more to a person who has MaxUpcomingVacations of that kind.
var ErrTooManyVacations = errors.New("too many vacations")

// VacationOverlapError is a vacation that shares days and a server with another of the same kind
// the person has: With is that one.
type VacationOverlapError struct{ With Vacation }

func (e VacationOverlapError) Error() string {
	return fmt.Sprintf("overlaps the vacation from %s to %s", e.With.From.Format("2006-01-02"), e.With.To.Format("2006-01-02"))
}

// CleanVacationNote trims the note; a note is one line of text.
func CleanVacationNote(s string) string { return strings.TrimSpace(s) }

// Validate checks the dates against today, the servers and the note: a vacation that already ended
// can't be set.
func (v Vacation) Validate(today time.Time) error {
	if err := validateSnowflake("discord_user_id", v.UserDiscordID); err != nil {
		return err
	}
	for _, g := range v.Guilds {
		if err := validateSnowflake("discord_guild_id", g.DiscordID); err != nil {
			return err
		}
	}
	switch {
	case v.Everywhere && len(v.Guilds) > 0:
		return invalid("a vacation is either everywhere or in some servers")
	case !v.Everywhere && len(v.Guilds) == 0:
		return invalid("pick at least one server")
	case v.ByAdmin && (v.Everywhere || len(v.Guilds) != 1):
		return invalid("a vacation an admin sets is in their server only")
	}
	if err := validateVacationNote(v.Note); err != nil {
		return err
	}
	from, to, today := TruncateDay(v.From), TruncateDay(v.To), TruncateDay(today)
	switch {
	case from.IsZero() || to.IsZero():
		return invalid("from and to are required")
	case to.Before(from):
		return invalid("to must not be before from")
	case to.Before(today):
		return invalid("the vacation has already ended")
	case to.Sub(from) >= MaxVacationDays*24*time.Hour:
		return ValidationError{Reason: fmt.Sprintf("a vacation can be at most %d days", MaxVacationDays)}
	case from.After(today.AddDate(0, 0, MaxVacationLead)):
		return ValidationError{Reason: fmt.Sprintf("a vacation can start at most %d days ahead", MaxVacationLead)}
	}
	return nil
}

func validateVacationNote(s string) error {
	if !utf8.ValidString(s) {
		return invalid("note must be text")
	}
	if utf8.RuneCountInString(s) > MaxVacationNote {
		return ValidationError{Reason: fmt.Sprintf("note can be at most %d characters", MaxVacationNote)}
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return invalid("note must be one line")
		}
	}
	return nil
}

// Started reports whether its first day is before today: those days are gone, so its first day
// and its servers can no longer change, only its last day and its note.
func (v Vacation) Started(today time.Time) bool {
	return TruncateDay(v.From).Before(TruncateDay(today))
}

// AppliesIn reports whether it applies in the guild.
func (v Vacation) AppliesIn(guildID string) bool {
	if v.Everywhere {
		return true
	}
	for _, g := range v.Guilds {
		if g.DiscordID == guildID {
			return true
		}
	}
	return false
}

// Overlaps reports whether both are of the same kind and share a day and a server: a person
// can't have two such vacations.
func (v Vacation) Overlaps(o Vacation) bool {
	if v.ByAdmin != o.ByAdmin || TruncateDay(v.To).Before(TruncateDay(o.From)) || TruncateDay(o.To).Before(TruncateDay(v.From)) {
		return false
	}
	if v.Everywhere || o.Everywhere {
		return true
	}
	for _, g := range o.Guilds {
		if v.AppliesIn(g.DiscordID) {
			return true
		}
	}
	return false
}

// Covers reports whether day is one of the vacation's days.
func (v Vacation) Covers(day time.Time) bool {
	day = TruncateDay(day)
	return !day.Before(TruncateDay(v.From)) && !day.After(TruncateDay(v.To))
}

// Vacations is a person's vacations that apply in one server.
type Vacations []Vacation

// Covers reports whether any of them covers day.
func (vs Vacations) Covers(day time.Time) bool {
	for _, v := range vs {
		if v.Covers(day) {
			return true
		}
	}
	return false
}
