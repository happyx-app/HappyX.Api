package http

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/happyx-app/HappyX.Api/internal/domain"
	"github.com/happyx-app/HappyX.Api/internal/usecase"
)

// The web dashboard's routes live under /web. The dashboard's nginx forwards
// https://<web>/api/web/... here, so the browser only ever talks to the web's origin and the
// session cookie is first-party.

// Identity logs users in with Discord.
type Identity interface {
	AuthURL(state string) string
	// InviteURL adds the bot and logs in, coming back to the login callback with guild_id.
	InviteURL(state string) string
	Viewer(ctx context.Context, code string) (domain.Viewer, error)
}

type Web struct {
	Identity   Identity
	SessionKey []byte
	// PublicURL is the dashboard's URL, e.g. https://happyx.example.com. Users land there
	// after logging in or out.
	PublicURL  string
	SessionTTL time.Duration
	Now        func() time.Time
}

const (
	sessionCookie = "happyx_session"
	stateCookie   = "happyx_oauth_state"
	nextCookie    = "happyx_oauth_next"
)

// nextPath matches the dashboard routes a login may return to, such as /g/123 or /game/123.
// Only letters, digits, "-", "_" and "/" are allowed, so the value can't leave the site.
var nextPath = regexp.MustCompile(`^/[A-Za-z0-9_-][A-Za-z0-9/_-]{0,199}$`)

// WithWeb enables the dashboard routes.
func (s *Server) WithWeb(w Web) *Server {
	if w.SessionTTL == 0 {
		w.SessionTTL = 12 * time.Hour
	}
	if w.Now == nil {
		w.Now = time.Now
	}
	w.PublicURL = strings.TrimRight(w.PublicURL, "/")
	s.web = &w
	return s
}

func (s *Server) webRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /web/auth/login", s.webLogin)
	mux.HandleFunc("GET /web/auth/invite", s.webInvite)
	mux.HandleFunc("GET /web/auth/callback", s.webCallback)
	mux.HandleFunc("POST /web/auth/logout", s.webLogout)
	mux.Handle("GET /web/me", s.requireViewer(s.webMe))
	mux.Handle("GET /web/me/moods", s.requireViewer(s.webMyMoods))
	mux.Handle("GET /web/me/games", s.requireViewer(s.webMyGames))
	mux.Handle("GET /web/me/data", s.requireViewer(s.webMyData))
	mux.Handle("DELETE /web/me/data", s.requireViewer(s.webEraseMyData))
	mux.Handle("GET /web/me/vacations", s.requireViewer(s.webMyVacations))
	mux.Handle("POST /web/me/vacations", s.requireViewer(s.webAddMyVacation))
	mux.Handle("PUT /web/me/vacations/{id}", s.requireViewer(s.webChangeMyVacation))
	mux.Handle("DELETE /web/me/vacations/{id}", s.requireViewer(s.webDeleteMyVacation))
	mux.Handle("PUT /web/guilds/{guildID}/me/survey", s.requireViewer(s.webSetMySurvey))
	mux.Handle("GET /web/guilds/{guildID}/vacations", s.requireViewer(s.webGuildVacations))
	mux.Handle("POST /web/guilds/{guildID}/vacations", s.requireViewer(s.webAddGuildVacation))
	mux.Handle("PUT /web/guilds/{guildID}/vacations/{id}", s.requireViewer(s.webChangeGuildVacation))
	mux.Handle("DELETE /web/guilds/{guildID}/vacations/{id}", s.requireViewer(s.webDeleteGuildVacation))
	mux.Handle("GET /web/guilds/{guildID}/report", s.requireViewer(s.webReport))
	mux.Handle("GET /web/guilds/{guildID}/events", s.requireViewer(s.webTeamEvents))
	mux.Handle("POST /web/guilds/{guildID}/events", s.requireViewer(s.webCreateTeamEvent))
	mux.Handle("PUT /web/guilds/{guildID}/events/{eventID}", s.requireViewer(s.webUpdateTeamEvent))
	mux.Handle("DELETE /web/guilds/{guildID}/events/{eventID}", s.requireViewer(s.webDeleteTeamEvent))
	mux.Handle("GET /web/guilds/{guildID}/health", s.requireViewer(s.webHealth))
	mux.Handle("PATCH /web/guilds/{guildID}/settings", s.requireViewer(s.webUpdateSettings))
	mux.Handle("GET /web/guilds/{guildID}/roles", s.requireViewer(s.webRoles))
	mux.Handle("GET /web/guilds/{guildID}/channels", s.requireViewer(s.webChannels))
	mux.Handle("DELETE /web/guilds/{guildID}", s.requireViewer(s.webDeleteGuild))
	mux.Handle("GET /web/guilds/{guildID}/access", s.requireViewer(s.webAccess))
	mux.Handle("PUT /web/guilds/{guildID}/access", s.requireViewer(s.webSetAccess))
	mux.Handle("GET /web/guilds/{guildID}/export", s.requireViewer(s.webGuildExport))
	mux.Handle("GET /web/guilds/{guildID}/game", s.requireViewer(s.webGame))
	mux.Handle("PUT /web/guilds/{guildID}/game/answer", s.requireViewer(s.webAnswerGame))
	mux.Handle("PUT /web/guilds/{guildID}/game/guesses", s.requireViewer(s.webGuessGame))
	mux.Handle("PUT /web/guilds/{guildID}/game/proposal", s.requireViewer(s.webProposeQuestion))
	mux.Handle("GET /web/guilds/{guildID}/canvas", s.requireViewer(s.webCanvas))
	mux.Handle("DELETE /web/guilds/{guildID}/canvas", s.requireViewer(s.webClearCanvas))
	mux.Handle("POST /web/guilds/{guildID}/canvas/strokes", s.requireViewer(s.webAddCanvasStroke))
	mux.Handle("DELETE /web/guilds/{guildID}/canvas/drawings/{drawingID}", s.requireViewer(s.webDeleteCanvasDrawing))
}

func (s *Server) secureCookies() bool { return strings.HasPrefix(s.web.PublicURL, "https://") }

func (s *Server) setCookie(w http.ResponseWriter, name, value string, maxAge time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: int(maxAge.Seconds()),
		HttpOnly: true, Secure: s.secureCookies(), SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: s.secureCookies(), SameSite: http.SameSiteLaxMode,
	})
}

// newState sets a fresh OAuth state cookie, which the callback checks against Discord's answer.
func (s *Server) newState(w http.ResponseWriter) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	state := hex.EncodeToString(b)
	s.setCookie(w, stateCookie, state, 10*time.Minute)
	return state, nil
}

func (s *Server) webLogin(w http.ResponseWriter, r *http.Request) {
	state, err := s.newState(w)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if next := r.URL.Query().Get("next"); nextPath.MatchString(next) {
		s.setCookie(w, nextCookie, next, 10*time.Minute)
	} else {
		s.clearCookie(w, nextCookie)
	}
	http.Redirect(w, r, s.web.Identity.AuthURL(state), http.StatusFound)
}

// webInvite sends the "Add to Discord" button to Discord, which needs no login: the same
// approval logs the user in, and the callback opens the new server's panel.
func (s *Server) webInvite(w http.ResponseWriter, r *http.Request) {
	state, err := s.newState(w)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.clearCookie(w, nextCookie)
	http.Redirect(w, r, s.web.Identity.InviteURL(state), http.StatusFound)
}

// snowflake matches a Discord ID, such as the guild_id Discord adds after an invite.
var snowflake = regexp.MustCompile(`^[0-9]{17,20}$`)

func (s *Server) webCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	c, err := r.Cookie(stateCookie)
	s.clearCookie(w, stateCookie)
	home := s.web.PublicURL + "/"
	if n, err := r.Cookie(nextCookie); err == nil && nextPath.MatchString(n.Value) {
		home += "#" + n.Value
	}
	// After adding the bot, its new server's panel; the web waits there until the bot has
	// registered it.
	if id := q.Get("guild_id"); snowflake.MatchString(id) {
		home = s.web.PublicURL + "/#/g/" + id + "?added=1"
	}
	s.clearCookie(w, nextCookie)
	if err != nil || q.Get("state") == "" || subtle.ConstantTimeCompare([]byte(c.Value), []byte(q.Get("state"))) != 1 {
		http.Redirect(w, r, s.web.PublicURL+"/?login=failed", http.StatusFound)
		return
	}
	if q.Get("code") == "" { // the user cancelled on Discord
		http.Redirect(w, r, s.web.PublicURL+"/", http.StatusFound)
		return
	}
	v, err := s.web.Identity.Viewer(r.Context(), q.Get("code"))
	if err != nil {
		s.log.Warn("discord login failed", "err", err)
		http.Redirect(w, r, s.web.PublicURL+"/?login=failed", http.StatusFound)
		return
	}
	s.setCookie(w, sessionCookie, signSession(s.web.SessionKey, v, s.web.Now().Add(s.web.SessionTTL)), s.web.SessionTTL)
	http.Redirect(w, r, home, http.StatusFound)
}

func (s *Server) webLogout(w http.ResponseWriter, _ *http.Request) {
	s.clearCookie(w, sessionCookie)
	w.WriteHeader(http.StatusNoContent)
}

type viewerHandler func(w http.ResponseWriter, r *http.Request, v domain.Viewer)

func (s *Server) requireViewer(next viewerHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "not logged in")
			return
		}
		v, err := verifySession(s.web.SessionKey, c.Value, s.web.Now())
		if err != nil {
			s.clearCookie(w, sessionCookie)
			writeError(w, http.StatusUnauthorized, "not logged in")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next(w, r, v)
	})
}

type viewerDTO struct {
	DiscordID string `json:"discord_user_id"`
	Username  string `json:"username"`
	Avatar    string `json:"avatar,omitempty"`
}

func (s *Server) webMe(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	gs, err := s.svc.VisibleGuilds(r.Context(), v)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	games, err := s.svc.GameGuilds(r.Context(), v)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	members, err := s.svc.MemberGuilds(r.Context(), v)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	paused, err := s.svc.PausedGuilds(r.Context(), v)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// Games and member servers are open to every member, so they only name the server, not
	// its settings.
	type gameGuildDTO struct {
		DiscordID string `json:"discord_guild_id"`
		Name      string `json:"name"`
	}
	// access is "view" (reports), "manage" (reports and settings) or "owner" (also who has
	// access, and deleting the server).
	type myGuildDTO struct {
		guildDTO
		Access string `json:"access"`
		// The main admin's names, for viewers who aren't owners: whom to ask for permission.
		// admin_display_name is the one the server shows.
		AdminUsername    string `json:"admin_username,omitempty"`
		AdminDisplayName string `json:"admin_display_name,omitempty"`
	}
	out := struct {
		User   viewerDTO      `json:"user"`
		Guilds []myGuildDTO   `json:"guilds"`
		Games  []gameGuildDTO `json:"games"`
		// Servers with HappyX where the user is a member without access to the dashboard.
		MemberGuilds []gameGuildDTO `json:"member_guilds"`
		// Servers where the user is in the Discord server but paused the survey.
		PausedGuilds []gameGuildDTO `json:"paused_guilds"`
	}{viewerDTO{v.DiscordID, v.Username, v.Avatar}, []myGuildDTO{}, []gameGuildDTO{}, []gameGuildDTO{}, []gameGuildDTO{}}
	for _, g := range gs {
		out.Guilds = append(out.Guilds, myGuildDTO{toGuildDTO(g.Guild), g.Level.String(), g.AdminUsername, g.AdminDisplayName})
	}
	for _, g := range games {
		out.Games = append(out.Games, gameGuildDTO{g.DiscordID, g.Name})
	}
	for _, g := range members {
		out.MemberGuilds = append(out.MemberGuilds, gameGuildDTO{g.DiscordID, g.Name})
	}
	for _, g := range paused {
		out.PausedGuilds = append(out.PausedGuilds, gameGuildDTO{g.DiscordID, g.Name})
	}
	writeJSON(w, http.StatusOK, out)
}

// webSetMySurvey pauses or resumes the survey for the logged-in user in one server:
// {"active": true} is the web's way of /happyx resume.
func (s *Server) webSetMySurvey(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	if !requireJSON(w, r) {
		return
	}
	var in struct {
		Active *bool `json:"active"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Active == nil {
		writeError(w, http.StatusBadRequest, "active is required")
		return
	}
	if err := s.svc.SetMySurvey(r.Context(), v, r.PathValue("guildID"), *in.Active); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"active": *in.Active})
}

func (s *Server) webReport(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	g, err := s.svc.ViewerGuild(r.Context(), v, r.PathValue("guildID"), domain.AccessView)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeReport(w, r, g)
}

// webHealth tells the dashboard who the survey reaches now and how the last one went.
func (s *Server) webHealth(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	g, err := s.svc.ViewerGuild(r.Context(), v, r.PathValue("guildID"), domain.AccessView)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	h, err := s.svc.GuildHealth(r.Context(), g)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toHealthDTO(h))
}

// healthDTO is who the survey reaches now and how the last one went, for the dashboard and the
// bot's /happyx status.
type healthDTO struct {
	Audience   int            `json:"audience"`
	OptedOut   int            `json:"opted_out"`
	OnVacation int            `json:"on_vacation"`
	LastSurvey *lastSurveyDTO `json:"last_survey"`
	// TeamChannel: where HappyX posts to the team; can_post is left out when nobody knows.
	TeamChannel *teamChannelDTO `json:"team_channel"`
}

type teamChannelDTO struct {
	ID      string `json:"id"`
	CanPost *bool  `json:"can_post,omitempty"`
}

type lastSurveyDTO struct {
	Day        string `json:"day"`
	Recipients int    `json:"recipients"`
	Failed     int    `json:"failed"`
	ClosedDMs  int    `json:"closed_dms"`
}

func toHealthDTO(h domain.GuildHealth) healthDTO {
	out := healthDTO{Audience: h.Audience, OptedOut: h.OptedOut, OnVacation: h.OnVacation}
	if l := h.LastSurvey; l != nil {
		out.LastSurvey = &lastSurveyDTO{Day: l.Day.Format(dateLayout), Recipients: l.Recipients, Failed: l.Failed, ClosedDMs: l.ClosedDMs}
	}
	if c := h.TeamChannel; c != nil {
		out.TeamChannel = &teamChannelDTO{ID: c.DiscordID, CanPost: c.CanPost}
	}
	return out
}

// webUpdateSettings changes a server's settings from the dashboard: the same options as the
// bot's /happyx config, except who receives the reports (see webSetAccess). It needs the
// "manage" level.
func (s *Server) webUpdateSettings(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	if !requireJSON(w, r) {
		return
	}
	g, err := s.svc.ViewerGuild(r.Context(), v, r.PathValue("guildID"), domain.AccessManage)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		Anonymous          *bool          `json:"anonymous"`
		AnonymityThreshold *int           `json:"anonymity_threshold"`
		SurveyEnabled      *bool          `json:"survey_enabled"`
		Timezone           *string        `json:"timezone"`
		Language           *string        `json:"language"`
		SurveyHour         *int           `json:"survey_hour"`
		ReportFrequency    *string        `json:"report_frequency"`
		ReportDM           *bool          `json:"report_dm"`
		GamesEnabled       *bool          `json:"games_enabled"`
		KudosChannelID     *string        `json:"kudos_channel_id"` // "" posts where the command is used
		TeamChannelID      *string        `json:"team_channel_id"`  // "" posts in the kudos channel
		TeamSummary        *bool          `json:"team_summary"`
		WorkingDays        *[]int         `json:"working_days"`
		SurveyMessage      *string        `json:"survey_message"` // "" goes back to the default text
		SurveyRoles        *roleFilterDTO `json:"survey_roles"`
		GameRoles          *roleFilterDTO `json:"game_roles"`
		CanvasEnabled      *bool          `json:"canvas_enabled"`
	}
	if !decode(w, r, &in) {
		return
	}
	p := usecase.SettingsPatch{
		SurveyEnabled: in.SurveyEnabled, AnonymityThreshold: in.AnonymityThreshold,
		Anonymous: in.Anonymous, Timezone: in.Timezone, Language: in.Language, SurveyHour: in.SurveyHour,
		GamesEnabled: in.GamesEnabled, KudosChannelID: in.KudosChannelID, TeamChannelID: in.TeamChannelID, TeamSummary: in.TeamSummary, SurveyMessage: in.SurveyMessage, ReportDM: in.ReportDM,
		SurveyRoles: in.SurveyRoles.patch(), GameRoles: in.GameRoles.patch(), CanvasEnabled: in.CanvasEnabled,
	}
	if in.ReportFrequency != nil {
		f := domain.ReportFrequency(*in.ReportFrequency)
		p.ReportFrequency = &f
	}
	if !s.patchWorkingDays(w, r, in.WorkingDays, &p) {
		return
	}
	g, err = s.svc.UpdateGuildSettings(r.Context(), g.DiscordID, p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.log.Info("settings changed from the dashboard", "guild", g.DiscordID, "by", v.DiscordID)
	writeJSON(w, http.StatusOK, toGuildDTO(g))
}

// webRoles lists the server's Discord roles, highest first, for the settings' role pickers.
func (s *Server) webRoles(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	roles, err := s.svc.GuildRoles(r.Context(), v, r.PathValue("guildID"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]roleDTO, 0, len(roles))
	for _, ro := range roles {
		out = append(out, roleDTO{DiscordID: ro.DiscordID, Name: ro.Name, Color: ro.Color, Position: ro.Position})
	}
	writeJSON(w, http.StatusOK, out)
}

// webChannels lists the server's text and announcement channels, in Discord's order, for the
// kudos channel picker.
func (s *Server) webChannels(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	channels, err := s.svc.GuildChannels(r.Context(), v, r.PathValue("guildID"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]channelDTO, 0, len(channels))
	for _, c := range channels {
		out = append(out, channelDTO{DiscordID: c.DiscordID, Name: c.Name, Category: c.Category, Position: c.Position, CanPost: c.CanPost})
	}
	writeJSON(w, http.StatusOK, out)
}

// webDeleteGuild deletes a server and all its data from HappyX. The body must name the server
// ({"confirm_name": "..."}) so a stray request can't delete it. The bot leaves the server shortly
// after.
func (s *Server) webDeleteGuild(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	if !requireJSON(w, r) {
		return
	}
	var in struct {
		ConfirmName string `json:"confirm_name"`
	}
	if !decode(w, r, &in) {
		return
	}
	guildID := r.PathValue("guildID")
	if err := s.svc.DeleteGuild(r.Context(), v, guildID, in.ConfirmName); err != nil {
		s.fail(w, r, err)
		return
	}
	s.log.Info("guild deleted from the dashboard", "guild", guildID, "by", v.DiscordID)
	w.WriteHeader(http.StatusNoContent)
}

type grantDTO struct {
	Kind  string `json:"kind"` // "user" or "role"
	ID    string `json:"id"`
	Level string `json:"level"` // "view" or "manage"
}

type accessDTO struct {
	AdminDiscordID string      `json:"admin_discord_user_id"`
	Grants         []grantDTO  `json:"grants"`
	Roles          []roleDTO   `json:"roles"`
	Members        []memberDTO `json:"members"`
}

func toAccessDTO(a usecase.AccessSettings) accessDTO {
	out := accessDTO{AdminDiscordID: a.Guild.AdminDiscordID, Grants: []grantDTO{}, Roles: []roleDTO{}, Members: []memberDTO{}}
	for _, g := range a.Grants {
		out.Grants = append(out.Grants, grantDTO{Kind: string(g.Kind), ID: g.TargetID, Level: g.Level.String()})
	}
	for _, ro := range a.Roles {
		out.Roles = append(out.Roles, roleDTO{DiscordID: ro.DiscordID, Name: ro.Name, Color: ro.Color, Position: ro.Position})
	}
	for _, m := range a.Members {
		out.Members = append(out.Members, memberDTO{DiscordID: m.DiscordID, Username: m.Username, DisplayName: m.DisplayName, Active: m.Active, CreatedAt: m.CreatedAt})
	}
	return out
}

// webAccess returns who has access to a server, with the roles and members to choose from.
// Only owners (the main admin, the server's owner and its Discord Administrators) may see it.
func (s *Server) webAccess(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	a, err := s.svc.GuildAccessSettings(r.Context(), v, r.PathValue("guildID"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toAccessDTO(a))
}

// webSetAccess changes the main admin, who receives the reports, and replaces the grants.
func (s *Server) webSetAccess(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	if !requireJSON(w, r) {
		return
	}
	var in struct {
		AdminDiscordID string     `json:"admin_discord_user_id"`
		Grants         []grantDTO `json:"grants"`
	}
	if !decode(w, r, &in) {
		return
	}
	grants := make([]domain.AccessGrant, 0, len(in.Grants))
	for _, g := range in.Grants {
		level, err := domain.ParseGrantLevel(g.Level)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		grants = append(grants, domain.AccessGrant{Kind: domain.GrantKind(g.Kind), TargetID: g.ID, Level: level})
	}
	a, err := s.svc.SetGuildAccess(r.Context(), v, r.PathValue("guildID"), in.AdminDiscordID, grants)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.log.Info("access changed from the dashboard", "guild", a.Guild.DiscordID, "by", v.DiscordID,
		"admin", a.Guild.AdminDiscordID, "grants", len(a.Grants))
	writeJSON(w, http.StatusOK, toAccessDTO(a))
}

// requireJSON guards the dashboard's writes. A JSON body can't be sent cross-site without a CORS
// preflight, which this API never grants; together with the SameSite cookie this keeps other
// sites from writing on a viewer's behalf.
func requireJSON(w http.ResponseWriter, r *http.Request) bool {
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(ct) != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return false
	}
	return true
}

type evolutionDTO struct {
	DiscordGuildID string `json:"discord_guild_id"`
	Name           string `json:"name"`
	Timezone       string `json:"timezone"`
	// Anonymous is whether today's answer is anonymous, so members can see whether the admin
	// sees who answers. NamedSince, once anonymity was turned off, is the first day with names.
	Anonymous  bool   `json:"anonymous"`
	NamedSince string `json:"named_since,omitempty"`
	// AnonymityThreshold is the fewest people whose anonymous answers a day needs before admins
	// see more than how many answered.
	AnonymityThreshold int         `json:"anonymity_threshold"`
	Responses          int         `json:"responses"`
	Average            float64     `json:"average"`
	Streak             int         `json:"streak"`
	Entries            []myMoodDTO `json:"entries"`
	// SurveyDays are the days the survey went out in the server since the person joined it;
	// Vacations, the person's days off there that touch the period, past ones included.
	SurveyDays []string           `json:"survey_days"`
	Vacations  []vacationRangeDTO `json:"vacations"`
	// Events are the server's team events that touch the period.
	Events []teamEventDTO `json:"events"`
}

type vacationRangeDTO struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type myMoodDTO struct {
	Day     string `json:"day"`
	Mood    int    `json:"mood"`
	Message string `json:"message,omitempty"`
}

// dayRange reads ?from=&to= (YYYY-MM-DD), by default the last 30 days. On a bad value it
// answers 400 and returns false.
func (s *Server) dayRange(w http.ResponseWriter, r *http.Request) (from, to time.Time, ok bool) {
	q := r.URL.Query()
	to = domain.TruncateDay(s.web.Now().UTC())
	from = to.AddDate(0, 0, -29)
	if q.Get("from") != "" || q.Get("to") != "" {
		var err1, err2 error
		from, err1 = time.Parse(dateLayout, q.Get("from"))
		to, err2 = time.Parse(dateLayout, q.Get("to"))
		if err1 != nil || err2 != nil {
			writeError(w, http.StatusBadRequest, "from and to must both be YYYY-MM-DD")
			return from, to, false
		}
	}
	return from, to, true
}

// webMyMoods returns the viewer's own answers in every server for ?from=&to= (YYYY-MM-DD),
// by default the last 30 days.
func (s *Server) webMyMoods(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	from, to, ok := s.dayRange(w, r)
	if !ok {
		return
	}
	evs, err := s.svc.Evolution(r.Context(), v, from, to)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := struct {
		From   string         `json:"from"`
		To     string         `json:"to"`
		Guilds []evolutionDTO `json:"guilds"`
	}{from.Format(dateLayout), to.Format(dateLayout), []evolutionDTO{}}
	for _, ev := range evs {
		d := evolutionDTO{
			DiscordGuildID: ev.Guild.DiscordID, Name: ev.Guild.Name, Timezone: ev.Guild.Settings.Timezone, Anonymous: ev.AnonymousToday,
			AnonymityThreshold: ev.ThresholdToday,
			Responses:          ev.Responses, Average: ev.Average, Streak: ev.Streak, Entries: []myMoodDTO{},
		}
		if n := ev.Guild.Settings.NamedSince; !n.IsZero() {
			d.NamedSince = n.Format(dateLayout)
		}
		for _, e := range ev.Entries {
			d.Entries = append(d.Entries, myMoodDTO{Day: e.Day.Format(dateLayout), Mood: int(e.Mood), Message: e.Message})
		}
		d.SurveyDays = make([]string, 0, len(ev.SurveyDays))
		for _, day := range ev.SurveyDays {
			d.SurveyDays = append(d.SurveyDays, day.Format(dateLayout))
		}
		d.Vacations = make([]vacationRangeDTO, 0, len(ev.Vacations))
		for _, vac := range ev.Vacations {
			d.Vacations = append(d.Vacations, vacationRangeDTO{From: vac.From.Format(dateLayout), To: vac.To.Format(dateLayout)})
		}
		d.Events = toTeamEventDTOs(ev.Events)
		out.Guilds = append(out.Guilds, d)
	}
	writeJSON(w, http.StatusOK, out)
}
