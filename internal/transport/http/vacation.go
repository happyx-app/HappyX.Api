package http

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/happyx-app/HappyX.Api/internal/domain"
	"github.com/happyx-app/HappyX.Api/internal/usecase"
)

// vacationGuildDTO is one of the servers a vacation applies in.
type vacationGuildDTO struct {
	GuildID string `json:"discord_guild_id"`
	Name    string `json:"name"`
}

// vacationDTO is one of the person's vacations. everywhere says it applies in every server they
// are in; otherwise guilds lists where. set_by_admin says someone who manages that one server set
// it for them, and set_by_name who.
type vacationDTO struct {
	ID         int64              `json:"id"`
	From       string             `json:"from"`
	To         string             `json:"to"`
	Everywhere bool               `json:"everywhere"`
	Guilds     []vacationGuildDTO `json:"guilds"`
	Note       string             `json:"note"`
	SetByAdmin bool               `json:"set_by_admin"`
	SetByName  string             `json:"set_by_name,omitempty"`
}

func toVacationDTO(v domain.Vacation) vacationDTO {
	d := vacationDTO{v.ID, v.From.Format(dateLayout), v.To.Format(dateLayout), v.Everywhere, make([]vacationGuildDTO, 0, len(v.Guilds)), v.Note, v.ByAdmin, ""}
	for _, g := range v.Guilds {
		d.Guilds = append(d.Guilds, vacationGuildDTO{g.DiscordID, g.Name})
	}
	if v.ByAdmin {
		d.SetByName = v.SetByName
	}
	return d
}

func toVacationDTOs(vs []domain.Vacation) []vacationDTO {
	out := make([]vacationDTO, 0, len(vs))
	for _, v := range vs {
		out = append(out, toVacationDTO(v))
	}
	return out
}

// myVacationDTO is a vacation in the personal data export.
type myVacationDTO struct {
	vacationDTO
	CreatedAt time.Time `json:"created_at"`
}

func toMyVacationDTO(v domain.Vacation) myVacationDTO {
	return myVacationDTO{toVacationDTO(v), v.CreatedAt}
}

// decodeVacationDates reads "from" and "to" as YYYY-MM-DD.
func decodeVacationDates(w http.ResponseWriter, from, to string) (time.Time, time.Time, bool) {
	f, err1 := time.Parse(dateLayout, from)
	t, err2 := time.Parse(dateLayout, to)
	if err1 != nil || err2 != nil {
		writeError(w, http.StatusBadRequest, "from and to must be dates as YYYY-MM-DD")
		return f, t, false
	}
	return f, t, true
}

// decodeVacationInput reads {"from", "to", "everywhere", "discord_guild_ids", "note"}.
func decodeVacationInput(w http.ResponseWriter, r *http.Request) (usecase.VacationInput, bool) {
	var in struct {
		From       string   `json:"from"`
		To         string   `json:"to"`
		Everywhere bool     `json:"everywhere"`
		GuildIDs   []string `json:"discord_guild_ids"`
		Note       string   `json:"note"`
	}
	if !decode(w, r, &in) {
		return usecase.VacationInput{}, false
	}
	from, to, ok := decodeVacationDates(w, in.From, in.To)
	return usecase.VacationInput{From: from, To: to, Everywhere: in.Everywhere, GuildIDs: in.GuildIDs, Note: in.Note}, ok
}

// vacationID reads the {id} in the path.
func vacationID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "id must be a number")
		return 0, false
	}
	return id, true
}

// failVacation answers a vacation that couldn't be saved. 409 with "overlaps", the vacation it
// overlaps, so the page and the bot can name it; 409 with "max" when there are too many.
func (s *Server) failVacation(w http.ResponseWriter, r *http.Request, err error) {
	var overlap domain.VacationOverlapError
	switch {
	case errors.As(err, &overlap):
		writeJSON(w, http.StatusConflict, struct {
			Error    string      `json:"error"`
			Overlaps vacationDTO `json:"overlaps"`
		}{"overlaps another vacation", toVacationDTO(overlap.With)})
	case errors.Is(err, domain.ErrTooManyVacations):
		writeJSON(w, http.StatusConflict, struct {
			Error string `json:"error"`
			Max   int    `json:"max"`
		}{err.Error(), domain.MaxUpcomingVacations})
	default:
		s.fail(w, r, err)
	}
}

// --- The person's own, from the bot ---

// userVacations lists the person's vacations that haven't ended, in every server.
func (s *Server) userVacations(w http.ResponseWriter, r *http.Request) {
	vs, err := s.svc.UserVacations(r.Context(), r.PathValue("userID"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toVacationDTOs(vs))
}

// addUserVacation is /happyx vacation: one more of the person's own vacations.
func (s *Server) addUserVacation(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeVacationInput(w, r)
	if !ok {
		return
	}
	v, err := s.svc.AddUserVacation(r.Context(), r.PathValue("userID"), in)
	if err != nil {
		s.failVacation(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, toVacationDTO(v))
}

func (s *Server) changeUserVacation(w http.ResponseWriter, r *http.Request) {
	id, ok := vacationID(w, r)
	if !ok {
		return
	}
	in, ok := decodeVacationInput(w, r)
	if !ok {
		return
	}
	v, err := s.svc.ChangeUserVacation(r.Context(), r.PathValue("userID"), id, in)
	if err != nil {
		s.failVacation(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toVacationDTO(v))
}

func (s *Server) deleteUserVacation(w http.ResponseWriter, r *http.Request) {
	id, ok := vacationID(w, r)
	if !ok {
		return
	}
	if err := s.svc.DeleteUserVacation(r.Context(), r.PathValue("userID"), id); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- From the bot, in a server ---

// memberVacations lists the vacations that apply to the member in the server and haven't ended.
func (s *Server) memberVacations(w http.ResponseWriter, r *http.Request) {
	vs, err := s.svc.MemberVacations(r.Context(), r.PathValue("guildID"), r.PathValue("userID"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toVacationDTOs(vs))
}

// endMemberVacations ends the member's vacations that apply in the server and cover today, and
// lists them as they were.
func (s *Server) endMemberVacations(w http.ResponseWriter, r *http.Request) {
	vs, err := s.svc.EndMemberVacations(r.Context(), r.PathValue("guildID"), r.PathValue("userID"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toVacationDTOs(vs))
}

// vacationNotices lists the vacations admins set that the bot has to tell the person about by DM.
func (s *Server) vacationNotices(w http.ResponseWriter, r *http.Request) {
	vs, err := s.svc.VacationNotices(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	type noticeDTO struct {
		ID      int64  `json:"id"`
		GuildID string `json:"discord_guild_id"`
		UserID  string `json:"discord_user_id"`
		SetByID string `json:"set_by_discord_user_id"`
		From    string `json:"from"`
		To      string `json:"to"`
		// Changed: the admin changed one the person was already told about.
		Changed bool `json:"changed"`
	}
	out := make([]noticeDTO, 0, len(vs))
	for _, v := range vs {
		if len(v.Guilds) != 1 { // an admin's is always in their one server
			continue
		}
		out = append(out, noticeDTO{v.ID, v.Guilds[0].DiscordID, v.UserDiscordID, v.SetByDiscordID, v.From.Format(dateLayout), v.To.Format(dateLayout), v.NoticeChanged})
	}
	writeJSON(w, http.StatusOK, out)
}

// doneVacationNotice records the bot told the person, or gave up because their DMs are closed.
func (s *Server) doneVacationNotice(w http.ResponseWriter, r *http.Request) {
	id, ok := vacationID(w, r)
	if !ok {
		return
	}
	if err := s.svc.DoneVacationNotice(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Web: the person's own ---

// webMyVacations returns the viewer's vacations that haven't ended, their own and the ones admins
// set for them, by start date; the servers their own can be in; and how many they can have.
func (s *Server) webMyVacations(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	vs, err := s.svc.MyVacations(r.Context(), v)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	gs, err := s.svc.MyVacationGuilds(r.Context(), v)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := struct {
		Vacations []vacationDTO      `json:"vacations"`
		Guilds    []vacationGuildDTO `json:"guilds"`
		Max       int                `json:"max"`
	}{toVacationDTOs(vs), make([]vacationGuildDTO, 0, len(gs)), domain.MaxUpcomingVacations}
	for _, g := range gs {
		out.Guilds = append(out.Guilds, vacationGuildDTO{g.DiscordID, g.Name})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) webAddMyVacation(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	if !requireJSON(w, r) {
		return
	}
	in, ok := decodeVacationInput(w, r)
	if !ok {
		return
	}
	vac, err := s.svc.AddMyVacation(r.Context(), v, in)
	if err != nil {
		s.failVacation(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, toVacationDTO(vac))
}

func (s *Server) webChangeMyVacation(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	if !requireJSON(w, r) {
		return
	}
	id, ok := vacationID(w, r)
	if !ok {
		return
	}
	in, ok := decodeVacationInput(w, r)
	if !ok {
		return
	}
	vac, err := s.svc.ChangeMyVacation(r.Context(), v, id, in)
	if err != nil {
		s.failVacation(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toVacationDTO(vac))
}

// webDeleteMyVacation removes one of the viewer's vacations: their own, or one an admin set.
func (s *Server) webDeleteMyVacation(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	if !requireJSON(w, r) {
		return
	}
	id, ok := vacationID(w, r)
	if !ok {
		return
	}
	if err := s.svc.DeleteMyVacation(r.Context(), v, id); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Web: admins ---

// guildVacationDTO is a member's vacation as the server's admins see it, with its note. set_here
// says an admin set it in this server: only those can be changed here. A member's own are theirs.
type guildVacationDTO struct {
	ID          int64  `json:"id"`
	UserID      string `json:"discord_user_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	From        string `json:"from"`
	To          string `json:"to"`
	Note        string `json:"note"`
	SetHere     bool   `json:"set_here"`
	SetByYou    bool   `json:"set_by_you"`
	SetByName   string `json:"set_by_name,omitempty"`
}

func toGuildVacationDTO(v domain.Vacation, viewer domain.Viewer) guildVacationDTO {
	d := guildVacationDTO{v.ID, v.UserDiscordID, v.Username, v.DisplayName, v.From.Format(dateLayout), v.To.Format(dateLayout), v.Note, v.ByAdmin, false, ""}
	if v.ByAdmin {
		d.SetByYou, d.SetByName = v.SetByDiscordID == viewer.DiscordID, v.SetByName
	}
	return d
}

// webGuildVacations lists the vacations that apply in the server to its members and haven't
// ended, and the members who can be given one. It needs the "manage" level.
func (s *Server) webGuildVacations(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	gv, err := s.svc.ListGuildVacations(r.Context(), v, r.PathValue("guildID"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	type memberDTO struct {
		ID          string `json:"discord_user_id"`
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
	}
	out := struct {
		Vacations []guildVacationDTO `json:"vacations"`
		Members   []memberDTO        `json:"members"`
	}{[]guildVacationDTO{}, []memberDTO{}}
	for _, vac := range gv.Vacations {
		out.Vacations = append(out.Vacations, toGuildVacationDTO(vac, v))
	}
	for _, m := range gv.Members {
		out.Members = append(out.Members, memberDTO{m.DiscordID, m.Username, m.DisplayName})
	}
	writeJSON(w, http.StatusOK, out)
}

// decodeGuildVacation reads {"from", "to"} and, when adding, "discord_user_id".
func decodeGuildVacation(w http.ResponseWriter, r *http.Request) (userID string, from, to time.Time, ok bool) {
	var in struct {
		UserID string `json:"discord_user_id"`
		From   string `json:"from"`
		To     string `json:"to"`
	}
	if !decode(w, r, &in) {
		return "", from, to, false
	}
	from, to, ok = decodeVacationDates(w, in.From, in.To)
	return in.UserID, from, to, ok
}

// webAddGuildVacation sets a member's vacation in this server; the bot tells them by DM.
func (s *Server) webAddGuildVacation(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	if !requireJSON(w, r) {
		return
	}
	userID, from, to, ok := decodeGuildVacation(w, r)
	if !ok {
		return
	}
	vac, err := s.svc.AddGuildVacation(r.Context(), v, r.PathValue("guildID"), userID, from, to)
	if err != nil {
		s.failVacation(w, r, err)
		return
	}
	s.log.Info("vacation set from the dashboard", "guild", r.PathValue("guildID"), "by", v.DiscordID, "user", vac.UserDiscordID)
	writeJSON(w, http.StatusCreated, toGuildVacationDTO(vac, v))
}

// webChangeGuildVacation changes the dates of a vacation set in this server.
func (s *Server) webChangeGuildVacation(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	if !requireJSON(w, r) {
		return
	}
	id, ok := vacationID(w, r)
	if !ok {
		return
	}
	_, from, to, ok := decodeGuildVacation(w, r)
	if !ok {
		return
	}
	vac, err := s.svc.ChangeGuildVacation(r.Context(), v, r.PathValue("guildID"), id, from, to)
	if err != nil {
		s.failVacation(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toGuildVacationDTO(vac, v))
}

// webDeleteGuildVacation removes a vacation set in this server.
func (s *Server) webDeleteGuildVacation(w http.ResponseWriter, r *http.Request, v domain.Viewer) {
	if !requireJSON(w, r) {
		return
	}
	id, ok := vacationID(w, r)
	if !ok {
		return
	}
	if err := s.svc.DeleteGuildVacation(r.Context(), v, r.PathValue("guildID"), id); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
