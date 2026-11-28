package http_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	httpapi "github.com/happyx-app/HappyX.Api/internal/transport/http"
)

// doList is do for routes that answer with a JSON array.
func doList(t *testing.T, srv *httptest.Server, method, path, body string) (int, []map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out []map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

// A member sets their own vacation on the web or with the bot; an admin sets one in their server,
// which the bot hears about once; the survey list leaves them out on those days.
func TestVacationRoutes(t *testing.T) {
	srv := newTestServer(t, func(s *httpapi.Server) { // 2026-10-22, a Thursday
		s.WithWeb(httpapi.Web{Identity: fakeDiscord{}, SessionKey: []byte("0123456789abcdef0123456789abcdef"), PublicURL: "http://happyx.test/"})
	})
	const other = "200000000000000002"
	for _, s := range []struct{ method, path, body string }{
		{"POST", "/v1/guilds", `{"discord_guild_id":"` + guildA + `","name":"A","admin_discord_user_id":"` + adminA + `"}`},
		{"PUT", "/v1/guilds/" + guildA + "/members/" + memberID, `{"username":"Mia"}`},
		{"PUT", "/v1/guilds/" + guildA + "/members/" + other, `{"username":"Olga"}`},
	} {
		if code, body := do(t, srv, s.method, s.path, key, s.body); code != 200 {
			t.Fatalf("%s %s: %d %v", s.method, s.path, code, body)
		}
	}
	surveyed := func() string {
		_, ms := doList(t, srv, "GET", "/v1/guilds/"+guildA+"/members?for=survey", "")
		var ids []string
		for _, m := range ms {
			ids = append(ids, m["discord_user_id"].(string))
		}
		return strings.Join(ids, ",")
	}

	m := newWebClient(t)
	login(t, srv, m, "member")
	if _, out := get(t, m, srv.URL+"/web/me/vacations"); len(out["vacations"].([]any)) != 0 || len(out["guilds"].([]any)) != 1 || out["max"] != float64(10) {
		t.Fatalf("no vacations yet: %v", out)
	}
	if code, _ := send(t, m, "POST", srv.URL+"/web/me/vacations", "text/plain", `{"from":"2026-10-22","to":"2026-10-23","everywhere":true}`); code != 415 {
		t.Fatalf("vacation without JSON: %d", code)
	}
	if code, out := send(t, m, "POST", srv.URL+"/web/me/vacations", "application/json", `{"from":"2026-10-22","to":"22/10","everywhere":true}`); code != 400 {
		t.Fatalf("bad date: %d %v", code, out)
	}
	code, mine := send(t, m, "POST", srv.URL+"/web/me/vacations", "application/json", `{"from":"2026-10-22","to":"2026-10-23","everywhere":true,"note":"¡Vacaciones!"}`)
	if code != 201 || mine["to"] != "2026-10-23" || mine["set_by_admin"] != false || mine["everywhere"] != true || mine["note"] != "¡Vacaciones!" {
		t.Fatalf("add own: %d %v", code, mine)
	}
	mineID := jsonNumber(mine["id"])
	if got := surveyed(); got != other {
		t.Fatalf("survey on vacation: %s", got)
	}
	// The day before, the vacation hadn't started: that day's survey went to both.
	if _, ms := doList(t, srv, "GET", "/v1/guilds/"+guildA+"/members?for=survey&day=2026-10-21", ""); len(ms) != 2 {
		t.Fatalf("recipients the day before: %v", ms)
	}
	for _, q := range []string{"?for=survey&day=21-10-2026", "?day=2026-10-21"} {
		if code, _ := do(t, srv, "GET", "/v1/guilds/"+guildA+"/members"+q, key, ""); code != 400 {
			t.Fatalf("%s: %d", q, code)
		}
	}
	// A second one in guild A only; one overlapping it is refused with the one it overlaps.
	if code, out := send(t, m, "POST", srv.URL+"/web/me/vacations", "application/json", `{"from":"2026-11-02","to":"2026-11-06","discord_guild_ids":["`+guildA+`"]}`); code != 201 || out["everywhere"] != false || len(out["guilds"].([]any)) != 1 {
		t.Fatalf("add in one server: %d %v", code, out)
	}
	code, out := send(t, m, "POST", srv.URL+"/web/me/vacations", "application/json", `{"from":"2026-11-06","to":"2026-11-09","everywhere":true}`)
	if overlaps, _ := out["overlaps"].(map[string]any); code != 409 || overlaps["from"] != "2026-11-02" {
		t.Fatalf("overlap: %d %v", code, out)
	}
	if code, out := doList(t, srv, "GET", "/v1/guilds/"+guildA+"/members/"+memberID+"/vacations", ""); code != 200 || len(out) != 2 || out[0]["from"] != "2026-10-22" {
		t.Fatalf("bot reads vacations: %d %v", code, out)
	}
	if code, out := send(t, m, "PUT", srv.URL+"/web/me/vacations/"+mineID, "application/json", `{"from":"2026-10-23","to":"2026-10-23","everywhere":true}`); code != 200 || out["from"] != "2026-10-23" || out["note"] != "" {
		t.Fatalf("change own: %d %v", code, out)
	}
	if code, _ := send(t, m, "DELETE", srv.URL+"/web/me/vacations/"+mineID, "application/json", ""); code != 204 {
		t.Fatalf("delete own: %d", code)
	}
	if code, _ := send(t, m, "DELETE", srv.URL+"/web/me/vacations/"+mineID, "application/json", ""); code != 404 {
		t.Fatalf("delete twice: %d", code)
	}
	if got := surveyed(); got != memberID+","+other && got != other+","+memberID {
		t.Fatalf("survey after removing the vacation: %s", got)
	}

	// The admin's card: members to pick from, and a vacation set here for Olga.
	a := newWebClient(t)
	login(t, srv, a, "adminA")
	if res, out := get(t, a, srv.URL+"/web/guilds/"+guildA+"/vacations"); res.StatusCode != 200 || len(out["members"].([]any)) != 2 || len(out["vacations"].([]any)) != 1 {
		t.Fatalf("guild vacations: %d %v", res.StatusCode, out)
	}
	if code, _ := get(t, m, srv.URL+"/web/guilds/"+guildA+"/vacations"); code.StatusCode != 404 {
		t.Fatalf("a member read the vacations card: %d", code.StatusCode)
	}
	code, set := send(t, a, "POST", srv.URL+"/web/guilds/"+guildA+"/vacations", "application/json", `{"discord_user_id":"`+other+`","from":"2026-10-22","to":"2026-10-30"}`)
	if code != 201 || set["set_here"] != true || set["set_by_you"] != true || set["username"] != "Olga" {
		t.Fatalf("admin sets: %d %v", code, set)
	}
	setID := jsonNumber(set["id"])
	if code, out := send(t, a, "PUT", srv.URL+"/web/guilds/"+guildA+"/vacations/"+setID, "application/json", `{"from":"2026-10-22","to":"2026-10-29"}`); code != 200 || out["to"] != "2026-10-29" {
		t.Fatalf("admin changes: %d %v", code, out)
	}
	// /happyx vacation from the bot: the person's own, by user.
	code, botVac := do(t, srv, "POST", "/v1/users/"+memberID+"/vacations", key, `{"from":"2026-10-22","to":"2026-10-22","everywhere":true}`)
	if code != 201 || botVac["everywhere"] != true {
		t.Fatalf("own vacation from the bot: %d %v", code, botVac)
	}
	if code, out := doList(t, srv, "GET", "/v1/users/"+memberID+"/vacations", ""); code != 200 || len(out) != 2 {
		t.Fatalf("bot lists the person's vacations: %d %v", code, out)
	}
	if code, out := do(t, srv, "PUT", "/v1/users/"+other+"/vacations/"+jsonNumber(botVac["id"]), key, `{"from":"2026-10-22","to":"2026-10-22","everywhere":true}`); code != 404 {
		t.Fatalf("changed someone else's from the bot: %d %v", code, out)
	}
	if got := surveyed(); got != "" {
		t.Fatalf("survey with both away: %s", got)
	}
	code, notices := doList(t, srv, "GET", "/v1/vacation-notices", "")
	if code != 200 || len(notices) != 1 || notices[0]["discord_user_id"] != other || notices[0]["set_by_discord_user_id"] != adminA || notices[0]["discord_guild_id"] != guildA {
		t.Fatalf("notices: %d %v", code, notices)
	}
	id := jsonNumber(notices[0]["id"])
	if code, _ := do(t, srv, "DELETE", "/v1/vacation-notices/"+id, key, ""); code != 204 {
		t.Fatalf("notice done: %d", code)
	}
	if _, notices := doList(t, srv, "GET", "/v1/vacation-notices", ""); len(notices) != 0 {
		t.Fatalf("notice still pending: %v", notices)
	}
	// Olga sees it on her page, with who set it, and can take it off; /happyx resume ends Mia's.
	o := newWebClient(t)
	login(t, srv, o, "user:"+other)
	_, olga := get(t, o, srv.URL+"/web/me/vacations")
	if vs := olga["vacations"].([]any); len(vs) != 1 || vs[0].(map[string]any)["set_by_admin"] != true {
		t.Fatalf("Olga's vacations: %v", olga)
	}
	if code, _ := send(t, o, "PUT", srv.URL+"/web/me/vacations/"+setID, "application/json", `{"from":"2026-10-22","to":"2026-10-22","everywhere":true}`); code != 404 {
		t.Fatalf("Olga changed one an admin set: %d", code)
	}
	if code, _ := send(t, o, "DELETE", srv.URL+"/web/me/vacations/"+setID, "application/json", ""); code != 204 {
		t.Fatalf("Olga removes it: %d", code)
	}
	if code, ended := doList(t, srv, "DELETE", "/v1/guilds/"+guildA+"/members/"+memberID+"/vacations", ""); code != 200 || len(ended) != 1 || ended[0]["to"] != "2026-10-22" {
		t.Fatalf("resume ends vacations: %d %v", code, ended)
	}
	if code, out := doList(t, srv, "GET", "/v1/guilds/"+guildA+"/members/"+memberID+"/vacations", ""); code != 200 || len(out) != 1 || out[0]["from"] != "2026-11-02" {
		t.Fatalf("after resume, the later one stays: %d %v", code, out)
	}
	if code, _ := do(t, srv, "DELETE", "/v1/users/"+memberID+"/vacations/"+jsonNumber(out0(t, srv)["id"]), key, ""); code != 204 {
		t.Fatalf("bot removes one: %d", code)
	}
}

// out0 is the first of Mia's vacations, as the bot lists them.
func out0(t *testing.T, srv *httptest.Server) map[string]any {
	t.Helper()
	_, out := doList(t, srv, "GET", "/v1/users/"+memberID+"/vacations", "")
	if len(out) == 0 {
		t.Fatal("no vacations")
	}
	return out[0]
}

func jsonNumber(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
