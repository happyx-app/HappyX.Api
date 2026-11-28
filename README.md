<div align="center">

<a href="https://github.com/happyx-app/HappyX"><img src="https://raw.githubusercontent.com/happyx-app/HappyX/main/docs/images/logo.svg" alt="HappyX logo" width="72" height="72"></a>

# HappyX.Api

The REST API behind **[HappyX](https://github.com/happyx-app/HappyX)**, the Discord bot that asks your team how they
feel every working day and turns the answers into reports.

[![CI](https://github.com/happyx-app/HappyX.Api/actions/workflows/ci.yml/badge.svg)](https://github.com/happyx-app/HappyX.Api/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.27-00ADD8?style=flat-square&logo=go&logoColor=white)](go.mod)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-18-4169E1?style=flat-square&logo=postgresql&logoColor=white)](migrations)
[![Image](https://img.shields.io/badge/ghcr.io-happyx--api-8b5cf6?style=flat-square&logo=docker&logoColor=white)](https://github.com/orgs/happyx-app/packages)

[HappyX](https://github.com/happyx-app/HappyX) ·
**Api** ·
[Bot](https://github.com/happyx-app/HappyX.Bot) ·
[Web](https://github.com/happyx-app/HappyX.Web) ·
[Bruno](https://github.com/happyx-app/HappyX.Bruno)

</div>

> [!TIP]
> New here? Start with the [main HappyX README](https://github.com/happyx-app/HappyX): what HappyX
> does, screenshots, the architecture and how to self-host the whole stack.

REST API for HappyX: members of a Discord server answer a daily mood survey (1-5, with an
optional message) and the server admin receives a weekly or monthly report.

Go, clean architecture, PostgreSQL. One API serves many Discord servers ("guilds") without
mixing their data.

## Layout

```
cmd/api                      entry point (config, wiring, graceful shutdown)
internal/domain              entities and rules (Guild, Member, MoodEntry, Report); no dependencies
internal/usecase             application logic + repository interfaces (ports)
internal/repository/postgres PostgreSQL adapters (pgx) and embedded migrations runner
internal/transport/http      JSON REST handlers and API key middleware
migrations                   SQL migrations, applied automatically on startup
```

Dependencies point inwards: `transport` and `repository` depend on `usecase`, which depends on `domain`.

## Multi-server isolation

The Discord guild ID is the tenant key. Every route that touches tenant data is under
`/v1/guilds/{guildID}`, and every query on members and moods filters by that guild. The same
Discord user in two servers is two separate members with separate histories. See
`TestGuildIsolation`.

## Anonymity

Guilds are anonymous by default: reports include messages but never who wrote them. An admin can
turn this off with `PATCH /v1/guilds/{guildID}` `{"anonymous": false}`.

Each answer remembers whether the guild was anonymous when it was given. Turning anonymity off
names answers from the next day on (`named_since` on the guild), so nobody answers today thinking
they are anonymous; earlier answers stay anonymous for good, also when they are changed later.
Turning anonymity back on hides every author again.

Anonymous comments come with their day and mood but no author, in the order they were written.
Comments from days below the anonymity threshold are left out, like those days' moods.

**Anonymity threshold.** `anonymity_threshold` (default 3, from 1 to 50) is the fewest people
whose anonymous answers a day needs before it shows more than counts. Below 3 an answer can point
to whoever gave it (with 2, an admin who answered works out the other one; with 1, a lone answer
shows as it is), so 3 is the default; an admin may still go lower, and the bot and the web tell
members so. A day with anonymous answers
from fewer people has `withheld: true` and keeps only `responses`. Nothing else from it counts
anywhere: not in the period's `average` or `distribution` (which may then add up to fewer than
`responses`), and not in the comments. Hiding only that day's own average would not be enough:
the period's figures minus the other days' would give it back, and so would two reports whose
periods differ by that day. Only anonymous answers count towards the threshold, because named ones
are known and would give the rest away. Each answer keeps the threshold in force when it was given,
and a day uses the highest of those and the current one, so lowering the threshold never shows a
day that already has answers (changing an answer keeps the higher one). Lowering it counts from the
next day: today's survey went out under the higher one, so answers for today and earlier keep it.
The guild then has `anonymity_threshold_since` (that next day) and `anonymity_threshold_before`;
both are left out otherwise. Raising it counts at once. Each day in a report says
the threshold it was judged by (`anonymity_threshold`), and the report's `anonymity_threshold` is
the highest of its withheld days' when that is above the current one. When every answer falls on withheld days, the report has
`withheld: true` and keeps only `responses` and `respondents`. The bot, the dashboard and the
server export read the same rule, so all of them apply it.

Kudos are the exception: they are public thanks posted in the server with both names, so reports
list them with names whatever the setting.

### Working days

Each guild has working days (`working_days`, Monday to Friday by default). The bot only sends the
daily survey on those days. Reports leave out non-working days unless someone answered on one, and
a member's streak isn't broken by them.

### Survey roles

Each guild chooses who receives the daily survey by Discord role (`survey_roles`):
`{"mode": "all"}` (everyone, the default), `{"mode": "except", "role_ids": [...]}` leaves out
members with any of the roles (e.g. external collaborators), and `{"mode": "only", "role_ids":
[...]}` sends it only to members with at least one of them. An excluded role wins over an
included one, and members who opted out never get it. The roles must exist in the server (1-50
of them). It is independent from dashboard access: the main admin still gets the reports. When a
role is deleted in Discord it drops off the list, and a list left empty goes back to everyone.
The bot asks for the survey's recipients with `GET /v1/guilds/{guildID}/members?for=survey`.

The «Who's who?» game has its own list, `game_roles`, with the same shape and rules. Members it
leaves out get no game DMs (`?for=game`), can't answer, guess or propose (403 from the bot
routes, 404 on the web) and don't see the game in `/web/me`.

### Custom survey message

Admins can write their own text for the daily survey (`survey_message`, at most 500 characters).
It is sent as written, in the language it was written in; empty means the default text in the
guild's language. It may use these variables, which the bot fills in for each person:
`{{user.name}}`, `{{user.mention}}`, `{{guild.name}}`, `{{date}}` and `{{weekday}}`. Any other
`{{...}}` is rejected with 400, so a typo never reaches members. `{{user.streak}}` is retired: a
message saved with it keeps working, but a new or changed message can't use it. The
anonymity notice, the mood buttons and «Don't ask me again» are always added by the bot below it.

### «Who's who?» game

A weekly icebreaker, off by default (`games_enabled`). On Monday the bot sends every member who
takes part a question in the guild's language and starts the round (`POST .../game/rounds`).
Members answer until Wednesday, from the DM or the web. From Thursday to Sunday they guess on the
web who wrote each answer; a round needs at least 3 answers. The authors and the ranking (most
right guesses, then fewest guesses) come out once the week is over, so game answers are never
anonymous and members are told so. Members who paused HappyX in the guild don't get the question,
can't play, and their answers and guesses drop out of the round.

From Thursday to Sunday members can also propose next week's question, one each (proposing again
replaces it), from the bot's Thursday DM or the web. On Monday one of them is drawn at random for
the round, whatever question the bot sent; with no proposals the bot's question is used. Who
proposed it stays secret until the results, when it comes out with the authors.

### Starting the survey

A server the bot joins starts with the survey off (`survey_enabled: false`), so nobody gets a DM
before the admin has set things up. The admin starts it from the bot's setup assistant or the
web settings, and can turn it off again the same way. While it is off, `POST .../dispatches`
answers 409 for `survey`, `game` and `game_guess` (also to older bots), and the report still goes
out. Servers that already used HappyX before this change keep it on.

### Team canvas

Off by default (`canvas_enabled`, only changed from the web). When it is on, whoever can open one
of the server's dashboard pages (its reports, or its game as a player) can draw on their
background with five pens. Each stroke is stored with its author, a `drawing_id` its drawing's
strokes share, a colour (`0`-`4`), an anchor (`[x, y]`, a fraction of the screen, so a drawing in
the margin stays in the margin) and its points in px from the anchor. Drawings stay until someone
erases them: members erase their own; those with **manage** see who drew what and erase any
drawing, or the whole canvas. Limits: 500 points a stroke, 60 strokes a minute a person and 3000
strokes a server (then 409 until something is erased). Turning the canvas off keeps the drawings.

## Credentials

All secrets come from environment variables; nothing is read from files in the repo.

| Variable | Purpose |
| --- | --- |
| `DATABASE_URL` | PostgreSQL connection string |
| `API_KEY_HASHES` | Comma separated SHA-256 hex digests of the API keys allowed to call `/v1` |
| `HTTP_ADDR` | Listen address, default `:8080` |
| `DISCORD_CLIENT_ID` | Discord application ID. Set it to enable the web dashboard login; the next three are then required |
| `DISCORD_CLIENT_SECRET` | Discord application OAuth2 secret |
| `WEB_URL` | Public URL of the dashboard, e.g. `https://happyx.example.com` |
| `SESSION_SECRET` | At least 32 random characters to sign dashboard sessions (`openssl rand -hex 32`) |
| `DEMO_ENABLED` | Optional, on by default with the dashboard. Set it to `false` to turn off the public demo (see «Public demo») |
| `ADMIN_KEY_HASH` | SHA-256 hex digest of the key [HappyX.Admin](https://github.com/happyx-app/HappyX.Admin) sends. Set it to turn on the admin API (see «Admin dashboard»); it must not be one of `API_KEY_HASHES` |
| `ADMIN_ADDR` | Listen address of the admin API, default `:8081`. Never publish this port |
| `BACKUP_DIR` | Optional. The database backups folder mounted read-only (e.g. `/backups`), so the admin dashboard can list the latest backups |

Clients (for now, only the Discord bot) send `Authorization: Bearer <key>`. The API stores only
the hash, so a leaked config does not leak a usable key. Give each client its own key so it can
be rotated on its own:

```sh
KEY=$(openssl rand -hex 32); echo "key: $KEY"; echo -n "$KEY" | sha256sum
```

Put the key in the bot's environment and the hash in `API_KEY_HASHES`. Locally use a git-ignored
`.env` (see `.env.example`); in production use the host's secret store.

## Web dashboard

People log in to [HappyX.Web](https://github.com/happyx-app/HappyX.Web) with Discord OAuth2 (scopes
`identify` and `guilds`). The dashboard's nginx forwards `/api/web/...` to this API's `/web/...`,
so the API itself doesn't need to be public. In the Discord application (OAuth2 > Redirects) add
`<WEB_URL>/api/web/auth/callback`.

Each user has one of these levels in a server:

- **owner**: the main admin (who receives the reports), and the server's owner and Discord
  Administrators. Everything below, plus choosing the main admin and who else has access, and
  deleting the server.
- **manage**: reports and the survey settings. Given to users or Discord roles by an owner.
- **view**: the dashboard and reports only. Given to users or Discord roles by an owner.

Grants only count while the person is still in the server; the bot keeps each member's roles and
the server's roles in sync. The `@everyone` role can't be granted. Discord permissions are read at login; the session is an
HMAC-signed HttpOnly cookie that lasts 12 hours and the API keeps no session state. The Discord
access token is used once at login and never stored. Reports keep the server's anonymity
setting. Servers a user can't see answer 404, like servers without HappyX.

| Method | Path | Notes |
| --- | --- | --- |
| GET | `/web/auth/login` | redirects to Discord |
| GET | `/web/auth/invite` | redirects to Discord to add the bot to a server (scopes `bot applications.commands`; View Channel, Send Messages and Embed Links for kudos). No login needed |
| GET | `/web/auth/callback` | Discord redirects here; sets the session and goes back to `WEB_URL` |
| POST | `/web/auth/logout` | 204 |
| GET | `/web/me` | `{user, guilds, games}`: the logged-in user, the servers they can see (each with its `access` level), and the servers where they can play (`discord_guild_id`, `name`) |
| GET | `/web/me/moods` | `?from=&to=` (default: last 30 days). The user's own answers in every server, one entry per server with `responses`, `average`, `streak`, `entries`, `anonymous` (whether today's answer is), `named_since` (once anonymity was turned off) `anonymity_threshold`, `survey_days` (the days the survey went out in that server since the user joined it, `YYYY-MM-DD`) `vacations` (the user's days off there that touch the period, past ones included, as `{from, to}`) and `events` (the server's team events that touch the period, as in `/web/guilds/{guildID}/events`) |
| GET | `/web/me/games` | `?from=&to=` (default: last 30 days). The user's own «Who's who?» score in every server where they play: `weeks` with `correct` and `guesses` for each finished round they guessed in |
| GET | `/web/me/vacations` | `{vacations, guilds, max}`: the user's vacations that haven't ended, by first day (`id`, `from`, `to`, `everywhere`, `guilds` (`discord_guild_id`, `name`; empty when `everywhere`), `note`, `set_by_admin`, `set_by_name` (the admin, for ones set by an admin), `created_at`), the servers they can pick (`discord_guild_id`, `name`) and `max`, how many of their own they can have. See «Vacations» |
| POST | `/web/me/vacations` | `from`, `to` (`YYYY-MM-DD`), `everywhere` (bool), `discord_guild_ids` (when not `everywhere`, at least one of `guilds`), `note` (optional, up to 80 characters, one line): adds one of the user's own vacations. 201 with it; 409 with `overlaps` (the vacation it shares a day and a server with) or `max`. Needs `Content-Type: application/json` |
| PUT | `/web/me/vacations/{id}` | same body: changes one of the user's own. Once it has started, `from` and the servers must stay as they are; only `to` and `note` change. Same 409s. Needs `Content-Type: application/json`. 404 if it isn't theirs |
| DELETE | `/web/me/vacations/{id}` | removes one of theirs, also one an admin set for them. Needs `Content-Type: application/json`. 204; 404 if it isn't theirs |
| GET | `/web/guilds/{guildID}/report` | same query and body as the `/v1` report |
| GET | `/web/guilds/{guildID}/health` | `audience` (members who would get the survey now: opted in, in the server, allowed by the survey roles, not on vacation), `opted_out`, `on_vacation`, and `last_survey` (`day`, `recipients`, `failed`, `closed_dms`: of the failed DMs, how many because the person has DMs closed; `null` if none in the last 14 days), and `team_channel`: where HappyX posts to the team, so where whoever has DMs closed can answer (the team channel, or else the kudos one; `null` with neither), as `id` and `can_post` (left out when the bot hasn't sent that channel) |
| GET | `/web/guilds/{guildID}/game` | `{current, previous, history}`: this week's round and last week's, as the member sees them (authors only once finished), and `history`, the finished rounds before those (up to 52 weeks, newest first) with the team's `guesses`/`correct`, the user's own `mine`/`my_guesses` and who wrote what, but nobody else's score. 404 unless games are on and the user takes part |
| PUT | `/web/guilds/{guildID}/game/answer` | `answer` (1-200): answer this week's question, Monday to Wednesday |
| PUT | `/web/guilds/{guildID}/game/guesses` | `{"guesses": {answerID: userID}}`: replaces the user's guesses, Thursday to Sunday. 204 |
| PUT | `/web/guilds/{guildID}/game/proposal` | `question` (1-200): propose next week's question, Thursday to Sunday. The game page's `proposal` is `{open, week, mine, count}`; rounds carry `proposed`, `my_question` and, once finished, `proposed_by` |
| GET | `/web/guilds/{guildID}/canvas` | `{enabled, version, can_moderate, max_strokes, strokes}`: the team canvas (see «Team canvas»), oldest stroke first. Each stroke has `id`, `drawing_id`, `color`, `anchor`, `points` (flat `[x0, y0, x1, y1…]`), `mine`, `created_at` and, for moderators (**manage**), `author` (`discord_user_id`, `username`). Strokes are empty while it is off, except for moderators. Sends an `ETag`: with `If-None-Match` it answers 304 until something changes. 404 for people who can't see the reports and don't play the game |
| POST | `/web/guilds/{guildID}/canvas/strokes` | `drawing_id` (1-36 letters, digits, `-`, `_`), `color` (`0`-`4`), `anchor` (`[x, y]`, 0 to 1), `points` (2 to 500 points, within 4000 px of the anchor): 201 with `{stroke, version}`. 409 while the canvas is off or full, 429 past 60 a minute. Needs `Content-Type: application/json` |
| DELETE | `/web/guilds/{guildID}/canvas/drawings/{drawingID}` | erases a drawing: the user's own, or any for moderators. `{version}`; 404 if there is nothing of theirs to erase. Needs `Content-Type: application/json` |
| DELETE | `/web/guilds/{guildID}/canvas` | erases the whole canvas. `{version}`. Needs **manage** and `Content-Type: application/json` |
| PATCH | `/web/guilds/{guildID}/settings` | any of `anonymous`, `anonymity_threshold`, `timezone`, `survey_hour`, `report_frequency`, `survey_enabled`, `report_dm`, `language`, `games_enabled`, `canvas_enabled`, `kudos_channel_id` (one of `/channels`; `""` posts the card where `/happyx kudos` is used), `team_channel_id` (one of `/channels`; `""` uses the kudos channel), `team_summary`, `working_days`, `survey_message` (see «Custom survey message»; `""` goes back to the default), `survey_roles` and `game_roles` (see «Survey roles»). Same rules as the `/v1` PATCH; the main admin changes in `/access`. Needs **manage** and `Content-Type: application/json`; 403 for **view** |
| GET | `/web/guilds/{guildID}/roles` | the server's Discord roles (`id`, `name`, `color`, `position`, highest first), for the settings' pickers. Needs **manage** |
| GET | `/web/guilds/{guildID}/channels` | the server's text and announcement channels (`id`, `name`, `category`, `position`, `can_post`), in Discord's order, for the kudos channel picker. Needs **manage** |
| GET | `/web/guilds/{guildID}/access` | `{admin_discord_user_id, grants, roles, members}`: `grants` are `{kind: "user"\|"role", id, level: "view"\|"manage"}`; `roles` (`id`, `name`, `color`, `position`, highest first) and `members` (still in the server, by name) are what can be picked. Needs **owner** |
| GET | `/web/guilds/{guildID}/vacations` | `{vacations, members}`: the vacations that apply in this server, of members still in it, that haven't ended, by first day (`id`, `discord_user_id`, `username`, `display_name`, `from`, `to`, `note` (the member's own note), `set_here`: set by an admin of this server, so admins can change it; `set_by_you`, `set_by_name`), the `members` who can be given one (`discord_user_id`, `username`, `display_name`). Other servers a member's vacation applies in aren't shown. Needs **manage** |
| POST | `/web/guilds/{guildID}/vacations` | `discord_user_id`, `from`, `to`: adds a vacation for the member in this server; the bot tells them by DM. 201; 409 with `overlaps` or `max` (counted among the ones set for them here). Needs **manage** and `Content-Type: application/json` |
| PUT | `/web/guilds/{guildID}/vacations/{id}` | `from`, `to`: changes one set here (same rules for started ones); the bot tells the member again. Needs **manage** and `Content-Type: application/json`. 404 if it wasn't set here |
| DELETE | `/web/guilds/{guildID}/vacations/{id}` | removes one set here. Needs **manage** and `Content-Type: application/json`. 204; 404 if it wasn't set here |
| GET | `/web/guilds/{guildID}/events` | `?from=&to=` (default: last 30 days). `{events}`: the server's team events that touch the period, by start date, each `{id, from, to, title, description, color}` (`description` left out when empty). Needs **view** |
| POST | `/web/guilds/{guildID}/events` | `from`, `to`, `title` (1–60 characters), `description` (optional, up to 280), `color` (optional: `yellow` by default, `orange`, `red`, `green`, `blue` or `pink`): marks an event on the chart. It can't end after today in the server's timezone; a server keeps up to 1000. Needs **manage** and `Content-Type: application/json`. 201 with the event |
| PUT | `/web/guilds/{guildID}/events/{eventID}` | same body: changes the event. Needs **manage** and `Content-Type: application/json`. 404 if it isn't this server's |
| DELETE | `/web/guilds/{guildID}/events/{eventID}` | removes the event. Needs **manage** and `Content-Type: application/json`. 204; 404 if it isn't this server's |
| PUT | `/web/guilds/{guildID}/access` | `admin_discord_user_id` and the full `grants` list (at most 50). The admin and granted users must be in the server, roles must exist. Needs **owner** and `Content-Type: application/json` |
| DELETE | `/web/guilds/{guildID}` | `confirm_name` (the server's name): deletes the server and all its data (members, moods, kudos, game, canvas, dispatches); the bot then leaves it. Needs **owner** and `Content-Type: application/json`. 204 |
| GET | `/web/guilds/{guildID}/export` | downloads the server's data as JSON (`happyx-server-data`): settings, members, survey answers, kudos, «Who's who?» rounds, the team canvas with who drew each stroke, and what admins told the team after reports (`team_notes`), and the events marked on the chart (`team_events`). Needs **owner**, and the same anonymity as the dashboard (see below) |
| GET | `/web/me/data` | downloads everything HappyX keeps about the logged-in user as JSON (`happyx-personal-data`): per server their membership, answers, kudos given and received, game answers, guesses and proposals, drawings on the team canvas, what they told the team after reports (`team_notes`), and which servers' reports they receive; and their `vacations` |
| DELETE | `/web/me/data` | `confirm_name` (the user's username): erases the user's answers, kudos (given and received), game activity, drawings and vacations in every server, and pauses the survey for them everywhere. Their member rows stay, without a username, so the bot doesn't sign them up again. Needs `Content-Type: application/json`. 204 |

Any logged-in user can read their own answers (`/web/me/moods`), whether or not they administer
the server: they are the author, so anonymity doesn't hide anything from them. The streak counts
consecutive days answered up to today in the server's timezone; not having answered yet today
doesn't break it, and neither do non-working days or the user's vacations.

### Vacations

On a vacation's days (both ends included, at most 90, starting at most a year ahead) the person
gets neither the survey nor the game in the servers it applies in:
`/v1/guilds/{guildID}/members?for=survey` and `?for=game` leave them out, so the bot doesn't count
them as recipients and the participation rate doesn't drop. Those days don't break their streak,
and they can still answer if they want to.

A person sets their own on the web or with `/happyx vacation`, as many as they need, up to 10 that
haven't ended. Each applies in every server they are in, also ones they join later (`everywhere`),
or only in the servers they pick. It can carry a `note` (up to 80 characters) that only the admins
of those servers see. Someone with **manage** on a server can set one for a member there, in case
they forgot: it applies in that server only, the bot tells the member by DM, and the member can
remove it but not change it. Admins can set up to 10 per member in each server. Both kinds apply
together.

Two vacations of the same kind can't share a day and a server: adding or changing one that would
clash gets a 409 with `overlaps`, the one it clashes with, and nothing is saved. A person's own and one
an admin set may overlap. A person's writes are serialized, so the limit and the overlap hold
under concurrent requests.

Once a vacation has started, its first day and its servers can't change, only its last day and
its note. Removing one, or ending it early, keeps the days that had already gone by, so they still
don't break the streak and «My evolution» still shows them. A server the person leaves stops
showing on their vacations; one left with no servers isn't listed and is deleted at night.
Vacations are kept 400 days after they end, the stretch over which streaks are counted, and then
deleted; erasing your data deletes them at once.

Personal data (GDPR): every logged-in user can download (`/web/me/data`) and erase
(`DELETE /web/me/data`) their own data. A server export never tells its managers more than the
dashboard does: a survey answer names its author only if the server is not anonymous now, the
answer was given while it wasn't either, and the author still takes part. The rest come summed
up by day (`anonymous_days`: answers, and the average unless the day is withheld), with their
comments apart in `anonymous_comments`, sorted by content, without day or mood and without those
of withheld days. Game answers appear once guessing starts and their authors once
the round is finished. Nightly database backups still hold erased data until they rotate.

`/web` routes use the session cookie and `/v1` routes use API keys; neither works on the other.

### Public demo

`/web/demo/{lang}/...` shows the dashboard of a made-up server, «Demo Team» (12 people, about
six months of answers, messages, kudos and «Who's who?» rounds), to anyone, without logging in.
It is what HappyX.Web shows at `/demo`. `{lang}` is `en` or `es` («Equipo Demo»): the team writes
in that language. Its routes are the dashboard's read routes with the same responses, always seen
as the demo's main admin:

| Method | Path |
| --- | --- |
| GET | `/web/demo/{lang}/me` |
| GET | `/web/demo/{lang}/me/moods` |
| GET | `/web/demo/{lang}/me/games` |
| GET | `/web/demo/{lang}/guilds/{guildID}/report` |
| GET | `/web/demo/{lang}/guilds/{guildID}/events` |
| GET | `/web/demo/{lang}/guilds/{guildID}/health` |
| GET | `/web/demo/{lang}/guilds/{guildID}/roles` |
| GET | `/web/demo/{lang}/guilds/{guildID}/channels` |
| GET | `/web/demo/{lang}/guilds/{guildID}/access` |
| GET | `/web/demo/{lang}/guilds/{guildID}/game` |
| GET | `/web/demo/{lang}/guilds/{guildID}/canvas` |

The demo server is not in the database. It lives in memory (`internal/repository/demo`) behind
its own `usecase.Service`, so the demo runs the same report code as real servers but can only
ever answer with the demo server (ID `100000000000000001`; any other ID is 404). The bot, the
admin dashboard, exports and backups never see it. Its history is worked out from the date, so a
day's answers never change and the last six months always end today. There are no write routes:
nothing a visitor does is saved. `DEMO_ENABLED=false` turns it off.

## Admin dashboard

[HappyX.Admin](https://github.com/happyx-app/HappyX.Admin) is a dashboard for whoever runs the
HappyX instance: how many servers use it, how much they answer and whether the service is healthy.
Its API is on a port of its own (`ADMIN_ADDR`), off unless `ADMIN_KEY_HASH` is set, which only
the HappyX.Admin container should reach. It takes `Authorization: Bearer <admin key>`; the bot's
keys and dashboard sessions don't work there, and the admin key works nowhere else.

It sees every server but only as counts: never a mood, a message, a username or any other text
members wrote. Each server shows its name, its number of members and answers, its response rate
and its settings. Latency and the bot's last call are kept in memory and start over when the API
restarts.

| Method | Path | Notes |
| --- | --- | --- |
| GET | `/admin/overview` | `guilds` (`with_bot`, `idle`: no answers for 14 days, `left`, `deleted`, `new_7d`, `left_7d`), `people` (`members`, `opted_out`, `active_today`, `active_7d`, `active_30d`, `repeat_7d`: answered 3 or more days), `usage`, `failed_7d` by kind, `days` (the last 30: `answers`, `with_message`, `recipients`, `answered`, `failed`), `weeks` (the last 12: `recipients`, `answered`, `answers`, `joins`, `leaves`, `guilds`) and `phase0` (`active_guilds`: 5 or more people answered in 7 days, `over_free`: survey reaches more than 15) |
| GET | `/admin/guilds` | every server: `status` (`active`, `idle` or `left`, with `purge_at`), `members`, `opted_out`, `active_7d`, `last_answer`, `recipients_7d`, `answered_7d`, `failed_7d` |
| GET | `/admin/guilds/{guildID}` | one server: `guild` as above, `settings` (only whether there is a custom message, never its text), the last 8 `weeks`, `kudos_7d`, `answers_30d`, `with_message_30d`, `last_report`, `game_answers_7d` |
| GET | `/admin/health` | `bot` (`last_seen`, `online`: called in the last 5 minutes), `api` (`version`, `started_at`, the last 24 `hours` with `requests`, `errors`, `p50_ms`, `p95_ms`), `deliveries` (the last 14 days, `sent` and `failed` by kind), `database` and `backups` |
| GET | `/admin/settings` | how the servers with the bot are set up: for each setting, `[{value, guilds}]` |

The response rate is `answered / recipients`: answers to the surveys whose recipients the bot
reported (see `PUT .../dispatches/{kind}/{period}`), so older surveys don't skew it.

## API

| Method | Path | Body | Notes |
| --- | --- | --- | --- |
| GET | `/health` | | public |
| GET | `/v1/guilds` | | active guilds (for the bot's scheduler) |
| POST | `/v1/guilds` | `discord_guild_id`, `name`, `admin_discord_user_id` | register on join; idempotent, keeps settings and the admin of a known server |
| GET | `/v1/guilds/{guildID}` | | |
| PATCH | `/v1/guilds/{guildID}` | any of `survey_enabled` (send the survey and the game; `false` for a new server until the admin starts it), `anonymous`, `timezone`, `survey_hour`, `report_frequency` (`weekly`/`monthly`), `report_dm` (send the report to the main admin by DM; default `true`, `false` means web and `/report` only), `language` (`en`, `es`, `pt-BR`…; default `en`), `admin_discord_user_id`, `kudos_channel_id` (`""` clears it; once the bot has sent the channels, it must be one of them), `team_channel_id` (where HappyX tells the team things: what admins say after a report and the Monday summary; `""` uses the kudos channel; same rule as `kudos_channel_id`), `team_summary` (post the week's summary in the team channel every Monday; default `true`), `games_enabled`, `working_days` (ISO days, `1` Monday to `7` Sunday, at least one; default `[1,2,3,4,5]`), `survey_roles` and `game_roles` (see «Survey roles») | |
| DELETE | `/v1/guilds/{guildID}` | | bot removed: stops surveys and hides the server from the dashboard. Data is kept 30 days in case the bot is added back, then deleted |
| GET | `/v1/removals` | | Discord IDs of the servers deleted from the dashboard that the bot must leave |
| DELETE | `/v1/removals/{guildID}` | | the bot has left the server. Until then `POST /v1/guilds` for it answers 410 |
| GET | `/v1/guilds/{guildID}/members` | | active members; `?for=survey` keeps only those the survey roles send the survey to, `?for=game` those the game roles let play (both leave out members on vacation today, or on `?day=YYYY-MM-DD`); `?with=streak` adds each one's `streak` (days in a row answering, omitted when 0); with `?for=survey` each member who hasn't answered in the guild since the privacy policy's date (`usecase.PrivacyPolicyDate`) has `policy_pending: true`, so the bot links the policy in their survey |
| PUT | `/v1/guilds/{guildID}/members` | `members`: up to 1000 `{discord_user_id, username, role_ids}` | bulk sync in one transaction: creates or refreshes each member's name and roles, keeping everyone's opt-in state |
| PUT | `/v1/guilds/{guildID}/members/{userID}` | `username`, `active` (optional), `role_ids` (optional) | create or rename; `active` omitted keeps an existing member's opt-in state, `true` opts in; `role_ids` omitted keeps their Discord roles |
| DELETE | `/v1/guilds/{guildID}/members/{userID}` | | opt out; `?left=true` when they left the server, which also ends their dashboard access |
| GET | `/v1/guilds/{guildID}/members/{userID}/vacations` | | the vacations that apply to the member in the server and haven't ended, by first day, as in `/v1/users/{userID}/vacations`. See «Vacations» |
| DELETE | `/v1/guilds/{guildID}/members/{userID}/vacations` | | `/happyx resume`: the vacations that cover today in this server (the member's own and the ones set for them here) end yesterday, so today's survey reaches them; one starting today is removed. Once today's survey has gone out, they end today instead, since it no longer reaches them (one starting today stays as a single day). Days already gone stay vacation; later ones stay. An own vacation for several servers ends in all of them. 200 with the ones it ended, as they were (empty if none) |
| GET | `/v1/vacation-notices` | | vacations an admin set (or changed) from the dashboard that the bot has to tell the member about by DM: `[{id, discord_guild_id, discord_user_id, set_by_discord_user_id, from, to, changed}]` (`changed`: the admin changed one the member was already told about), at most 100 |
| DELETE | `/v1/vacation-notices/{id}` | | the bot told the member (or couldn't: DMs closed). 204; 404 if it wasn't pending |
| GET | `/v1/guilds/{guildID}/members/{userID}/access` | | `{level}`: `none`, `view`, `manage` or `owner`, for the bot's admin commands. `?discord_admin=true` when Discord says they own the server or are an Administrator |
| PUT | `/v1/guilds/{guildID}/roles` | `roles`: `[{id, name, color, position}]` | replaces the server's roles; grants to roles that are gone are dropped. 204 |
| PUT | `/v1/guilds/{guildID}/channels` | `channels`: up to 500 `[{id, name, category, position, can_post}]` | replaces the server's text and announcement channels (`position` is the order in Discord's list, `can_post` whether the bot may post there); a deleted kudos or team channel is cleared. 204 |
| PUT | `/v1/guilds/{guildID}/members/{userID}/mood` | `mood` (1-5), `message` (optional, ≤500), `day` (optional `YYYY-MM-DD`, today or yesterday) | one answer per day; answering again replaces it. Without `message` the day's comment stays; `"message": ""` removes it |
| GET | `/v1/guilds/{guildID}/members/{userID}/moods` | `?from=YYYY-MM-DD&to=YYYY-MM-DD` (at most 31 days) | the member's own answers in the server, oldest first: `[{discord_user_id, day, mood, message}]`. The bot shows them only to that member: their week on the thanks card, or today's answer when they answer from a channel. 404 if they aren't a member |
| GET | `/v1/guilds/{guildID}/health` | | the same as `/web/guilds/{guildID}/health`, for `/happyx status`. 404 for an unknown server |
| GET | `/v1/guilds/{guildID}/report` | `?from=YYYY-MM-DD&to=YYYY-MM-DD` | without a range: last complete week or month. `audience` is how many people get the survey now (as in `/health`), omitted when 0 |
| POST | `/v1/guilds/{guildID}/kudos` | `from_discord_user_id`, `to_discord_user_id`, `message` (1-300) | 201 with the kudos and both usernames. Both must be known members (paused is fine), not the same person; at most 10 per giver per day (429) |
| POST | `/v1/guilds/{guildID}/game/rounds` | `week` (a Monday, `YYYY-MM-DD`), `question` (1-300) | starts the week's round, Monday to Wednesday, with a proposed question if there are any (`proposed`); idempotent (keeps the first question). 409 when games are off or answering is over |
| GET | `/v1/guilds/{guildID}/game/rounds/{week}` | | `phase` (`answering`/`guessing`/`finished`), `answers` count, `guessing_starts`, `last_day` |
| PUT | `/v1/guilds/{guildID}/game/rounds/{week}/answers/{userID}` | `answer` (1-200) | replaces an earlier answer. 403 for paused members, 409 once answering is over |
| PUT | `/v1/guilds/{guildID}/game/proposals/{userID}` | `question` (1-200) | proposes next week's question, replacing an earlier one; returns its `week`. 403 for paused members, 409 Monday to Wednesday |
| POST | `/v1/guilds/{guildID}/team-notes` | `author_discord_user_id` (a member), `from`, `to` (the report's period), `body` (1-1000), `channel_id`, `message_id` | records what an admin told the team after a report, once the bot has published it. 201 with the note (`id`, `author_username`, `posted_on`: today in the server's timezone…); 404 if the author isn't a member; 409 if the period already has a note (one per period) |
| GET | `/v1/guilds/{guildID}/team-notes` | `?from=YYYY-MM-DD&to=YYYY-MM-DD` | the note already told about that report period, so «Tell the team» pressed again edits it instead of posting another. 404 if none |
| GET | `/v1/guilds/{guildID}/team-notes/current` | `?day=YYYY-MM-DD` | the note the thanks card points to for answers on that day: the last one published from the previous working day up to the day before. 404 if none |
| GET | `/v1/guilds/{guildID}/team-notes/{noteID}` | | one note. 404 if it isn't this server's |
| PATCH | `/v1/guilds/{guildID}/team-notes/{noteID}` | `body` (1-1000) | after the bot edited the message: the new text |
| DELETE | `/v1/guilds/{guildID}/team-notes/{noteID}` | | after the bot deleted the message. 204 |
| GET | `/v1/guilds/{guildID}/channel-posts/{kind}` | | where the bot keeps its message of that kind in a channel: `{kind, channel_id, message_id, created_at}`. `kind` is `survey`: the daily survey for whoever doesn't get HappyX's DMs, answered privately from its button. 404 if there is none |
| PUT | `/v1/guilds/{guildID}/channel-posts/{kind}` | `channel_id`, `message_id` | after the bot published it: replaces the one before. 400 for an unknown kind |
| DELETE | `/v1/guilds/{guildID}/channel-posts/{kind}` | | after the message was deleted, or is gone. 204; 404 if none |
| GET | `/v1/users/{userID}/guilds` | | the active servers the user is in, whether or not they get the survey there, by name, each with `paused` (they paused the survey there): what `/happyx` in a DM with the bot can be about |
| GET | `/v1/users/{userID}/vacations` | | the user's vacations that haven't ended, in the servers they are still in, by first day: `[{id, from, to, everywhere, guilds, note, set_by_admin, set_by_name}]` (`guilds` as `{discord_guild_id, name}`) |
| POST | `/v1/users/{userID}/vacations` | `from`, `to`, `everywhere`, `discord_guild_ids`, `note` (optional) | `/happyx vacation`: adds one of the user's own, with today in UTC minus a day so no server's today is refused. 201 with it; 409 with `overlaps` or `max` |
| PUT | `/v1/users/{userID}/vacations/{id}` | same | changes one of their own (started ones: only `to` and `note`). 404 if it isn't theirs |
| DELETE | `/v1/users/{userID}/vacations/{id}` | | removes one of theirs, also one an admin set for them. 204; 404 if it isn't theirs |
| POST | `/v1/guilds/{guildID}/dispatches` | `kind` (`survey`/`report`/`game`/`game_guess`/`team_summary`; `team_summary`'s period is the summarised week's Monday, and it can be sent with the survey off), `period` (`YYYY-MM-DD`) | 201: go ahead and send; 409: already sent (or reached nobody 3 times). Makes scheduled sends exactly-once across restarts |
| GET | `/v1/guilds/{guildID}/dispatches/{kind}/{period}` | | whether the period was already claimed for sending: 200 if so, 404 if not (never claimed, or given back). The bot uses it to tell an admin who restarts the survey whether today's already went out |
| PUT | `/v1/guilds/{guildID}/dispatches/{kind}/{period}` | `recipients`, `failed` and `closed_dms` (optional, default 0) | after a claimed send: how many people it went to, how many DMs failed and, of those, how many because the person has DMs closed. 204; 404 if it wasn't claimed. Only counts, for the admin dashboard and the server's status |
| DELETE | `/v1/guilds/{guildID}/dispatches/{kind}/{period}` | | gives back a claim whose send reached nobody (the API or Discord failed, or every DM failed), so the next claim for that period can try again, up to 3 tries in all. 204; 404 if it isn't claimed or is already given back |

Errors are `{"error": "..."}` with 400 (validation), 401, 403 (not a member), 404, 409 (inactive guild, dispatch already claimed, games off or game step closed), 429 (kudos limit).

The report also has `kudos`: `count`, `givers`, `receivers` and up to five `highlights` (the
latest, newest first, each with `day`, both IDs and usernames, `message` and `created_at`) and
up to three `top_receivers` (`discord_user_id`, `username`, `count`, most first).

Days the bot reported how many people it sent the survey to carry `recipients`, and the report
then has `participation`: `recipients` (surveys sent on those days) and `answered` (answers on
those days, at most one per survey). Without any such day `participation` is left out.

## Development

```sh
docker run -d --name happyx-pg -e POSTGRES_PASSWORD=test -e POSTGRES_DB=happyx_test -p 55432:5432 postgres:18-alpine
export TEST_DATABASE_URL='postgres://postgres:test@localhost:55432/happyx_test?sslmode=disable'
go test -p 1 ./...
```

Database tests are skipped when `TEST_DATABASE_URL` is not set. To run the whole stack, use the
`docker-compose.yml` in [HappyX](https://github.com/happyx-app/HappyX).

## How it's built

HappyX is developed with AI assistance. Every change is reviewed and approved by the maintainer before it's merged.

## License

[AGPL-3.0](LICENSE). Versions published before 30 October 2026 (up to commit [`e38ac01`](https://github.com/happyx-app/HappyX.Api/tree/e38ac0184c4e3379a6f81c2c21c1c576a0c7bb34)) remain available under the MIT License.
