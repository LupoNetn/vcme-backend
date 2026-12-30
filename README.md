# vcme-backend

Go backend for VCME group video calls (up to 8 people per call): accounts, call links, and the WebSocket signaling layer (rooms, waiting room, SDP offer/answer, and ICE candidate routing) that lets browsers establish peer-to-peer WebRTC connections in a full mesh.

## Overview

WebRTC moves audio and video directly between browsers, but peers can't find each other on their own — they first need a signaling channel to exchange session descriptions (SDP offers/answers) and network candidates (ICE). That signaling channel, plus everything around it, is what this service provides.

A user signs up, creates a call, and gets a shareable call link. The host opens the call and a room is created in memory; guests who join are placed in a waiting room until the host accepts or declines them. Rooms hold up to **8 participants including the host**. Once accepted, the newcomer creates one `RTCPeerConnection` per existing participant and offers to each of them (full mesh: one peer connection per pair), and the server relays offers, answers, and ICE candidates between the specific participants they are addressed to. It also carries in-call chat, emoji reactions, and mute/video/screen-share state, and every roster event includes participant names and media flags so clients can render a named grid. Call metadata, participants, and call logs are persisted in PostgreSQL; the live rooms themselves exist only in server memory.

This repository is the backend only — the browser client that captures media and speaks WebRTC is a separate frontend.

## Features

Verified in the code in this repository:

- **Accounts** — signup and login with bcrypt-hashed passwords, JWT access/refresh token pairs, and a refresh endpoint (`internal/auth`, `internal/util`).
- **Call links** — authenticated users create calls with a title/description and receive a generated call link; a call can be looked up publicly by its link so guests can resolve it before joining.
- **Call management** — list all calls, list calls by host, end a call, and fetch a user's call logs (`internal/calls`).
- **WebSocket signaling** — a single `/ws/` endpoint authenticated by access token (query parameter), with typed JSON events routed to handlers (`internal/ws`).
- **Group rooms with a waiting room** — the host creates the room by joining first; later joiners wait until the host accepts (`accept_participant`) or declines (`decline_participant`) them. Only the host can accept/decline, accepted participants are recorded in the `call_participants` table, and a room is capped at 8 participants including the host (accepting beyond that returns an error and the guest stays in the waiting room). Host and guest reconnects preserve the room, roster, and waiting room instead of resetting them.
- **Targeted SDP/ICE relay** — `offer`, `answer`, and `ice_candidate` events are forwarded only to the addressed participant, after checking both sender and target are actually in the room, with the sender's ID attached.
- **Mesh bootstrapping** — a `get_initiator` event returns the list of existing participants a newly accepted peer should create offers to, plus the full roster with names and media state. The newcomer always offers; existing participants answer, so each pair gets exactly one peer connection.
- **Media state** — clients send `media_state` (muted / video off / screen sharing); the server stores it on the roster and broadcasts `media_state_changed` to everyone, sender included.
- **TURN credentials** — `GET /turn/credentials` (authenticated) proxies Metered's TURN credential API so the Metered API key never ships in the frontend. Without `METERED_API_KEY` it returns `503 {"error":"TURN is not configured"}` and calls rely on STUN only.
- **WebSocket origin check** — upgrades are accepted only from the configured `CLIENT_URL` origin (plus any `http://localhost:*` / `http://127.0.0.1:*` origin when `CLIENT_URL` is itself localhost, for local dev) or from non-browser clients with no `Origin` header.
- **In-call chat and reactions** — `send_chat_message` broadcasts to the room with the sender's display name resolved from the database; `send_emoji` broadcasts emoji reactions.
- **Lifecycle events** — participants are notified when someone leaves or disconnects (`participant_left` with the remaining roster), and everyone — waiting room included — is notified with `call_terminated` when the host leaves or disconnects, after which the room is deleted. Socket cleanup is idempotent and identity-checked, so a stale duplicate login cannot evict its newer replacement.
- **Persistence** — users, calls, call participants, and call logs in PostgreSQL via sqlc-generated queries and a `pgx` pool (max 10 connections).
- **CORS** — restricted to the configured client origin, with credentials allowed.

## Architecture

The service is a single Go binary built on the Gin HTTP framework. REST routes handle auth and call management; a WebSocket `Manager` owns all live connections and rooms, dispatching typed events to handlers. Both sides share the same sqlc-generated query layer over PostgreSQL. Media never passes through this server — once signaling completes, browsers talk peer-to-peer over WebRTC.

```mermaid
flowchart TD
    Host["Host browser<br/>(WebRTC client)"]
    Guest["Guest browser<br/>(WebRTC client)"]
    Gin["Gin router + CORS<br/>cmd/api"]
    Auth["Auth handlers<br/>signup / login / refresh"]
    Calls["Call handlers<br/>create link, list, end, logs"]
    WS["WebSocket manager<br/>connections, rooms,<br/>waiting rooms, event routing"]
    Queries["sqlc-generated queries<br/>internal/db"]
    PG[("PostgreSQL<br/>users, calls,<br/>call_participants, call_logs")]

    Host --> Gin
    Guest --> Gin
    Gin --> Auth
    Gin --> Calls
    Gin --> WS
    Auth --> Queries
    Calls --> Queries
    WS --> Queries
    Queries --> PG
    Host -. "WebRTC media (peer-to-peer,<br/>not via this server)" .-> Guest
```

### Signaling flow: guest joins a call

```mermaid
sequenceDiagram
    participant H as Host browser
    participant S as vcme-backend (WebSocket)
    participant G as Guest browser
    participant DB as PostgreSQL

    H->>S: Connect /ws/?token=... then join_room (call_id)
    S->>DB: Look up call host
    S-->>H: host_joined_room (room created)
    G->>S: Connect /ws/?token=... then join_room (call_id)
    S-->>G: waiting_room
    S-->>H: new_participant_request (guest id + name)
    H->>S: accept_participant (participant_id)
    S->>DB: Insert call_participants row
    S-->>G: accepted_into_room (all participants + roster details)
    S-->>H: new_participant (roster details)
    G->>S: get_initiator
    S-->>G: initiator_res (peers to offer to)
    G->>S: offer (target_id, SDP)
    S-->>H: offer (sender_id, SDP)
    H->>S: answer (target_id, SDP)
    S-->>G: answer (sender_id, SDP)
    G->>S: ice_candidate (target_id)
    S-->>H: ice_candidate
    Note over H,G: WebRTC peer connection established;<br/>media flows directly between browsers
```

## Tech stack

| Layer | Choice |
| --- | --- |
| Language | Go 1.25 (per `go.mod`) |
| HTTP | Gin (`gin-gonic/gin`) with `gin-contrib/cors` |
| WebSockets | Gorilla WebSocket (`gorilla/websocket`, pulled in as a dependency) |
| Database | PostgreSQL via `jackc/pgx/v5` connection pool |
| Queries | sqlc-generated Go from hand-written SQL (`sqlc.yaml`) |
| Auth | JWT access/refresh tokens (`golang-jwt`), bcrypt passwords (`golang.org/x/crypto`) |
| Config | Environment variables loaded with `joho/godotenv` |
| IDs | `google/uuid` |

## Project structure

```text
.
├── cmd/
│   └── api/              # Entrypoint, DB pool setup, Gin router + CORS + /health
├── internal/
│   ├── auth/             # Signup, login, refresh handlers/service/routes
│   ├── calls/            # Call-link creation, listing, ending, logs
│   ├── ws/               # WebSocket manager, rooms, clients, event handlers (+ tests)
│   ├── turn/             # Authenticated Metered TURN credentials proxy (+ tests)
│   ├── middleware/       # JWT auth middleware for REST routes
│   ├── config/           # Environment-based configuration
│   ├── db/               # sqlc-generated queries/models, migrations/, queries/
│   └── util/             # Tokens, password hashing, call-link generation, event sending
├── go.mod
└── sqlc.yaml             # sqlc code-generation config
```

## Getting started

### Prerequisites

- Go 1.25 or later
- A reachable PostgreSQL database
- A frontend client (for actual calls); the API and signaling can be exercised with HTTP/WebSocket tools alone

### 1. Configure environment variables

Copy [`.env.example`](.env.example) to `.env` in the repository root (loaded automatically via `godotenv`) and fill in your own values, or export the variables in your shell. See [Environment variables](#environment-variables).

### 2. Apply the database schema

The schema lives as timestamped SQL files in [`internal/db/migrations/`](internal/db/migrations/) (users, calls, call participants, call logs). Apply them to your PostgreSQL database in filename order with your migration tool of choice before starting the API. There is no migration runner command in this repository.

### 3. Run the server

```bash
go mod download
go run ./cmd/api
```

The server listens on `PORT` (default `8080`). `GET /health` returns `{"status": "healthy"}`.

### Regenerating database code

After changing SQL in `internal/db/queries/` or the schema in `internal/db/migrations/`:

```bash
sqlc generate
```

## Environment variables

Names only — set your own values; never commit real secrets.

| Variable | Required | Purpose |
| --- | --- | --- |
| `DATABASE_URL` | Yes | PostgreSQL connection string |
| `JWT_ACCESS_SECRET` | Yes | Signing secret for access tokens (also validates WebSocket connections) |
| `JWT_REFRESH_SECRET` | Yes | Signing secret for refresh tokens |
| `PORT` | No (default `8080`) | HTTP/WebSocket listen port |
| `CLIENT_URL` | No (default `http://localhost:5173`) | Allowed CORS origin for the frontend; also the only browser origin allowed to open the WebSocket (localhost origins are all allowed when this is a localhost URL) |
| `METERED_API_KEY` | No | Metered API key for TURN credentials; without it `GET /turn/credentials` returns 503 |
| `METERED_DOMAIN` | No (default `vcme.metered.live`) | Metered app domain the TURN credentials are fetched from |

## API

### REST endpoints

Call routes (except lookup by link) require a valid access token via the auth middleware.

| Method | Path | Access | Description |
| --- | --- | --- | --- |
| `GET` | `/health` | Public | Health check |
| `POST` | `/auth/signup` | Public | Create an account |
| `POST` | `/auth/login` | Public | Log in |
| `POST` | `/refresh` | Refresh token | Exchange a refresh token for a new access token |
| `POST` | `/calls/` | Authenticated | Create a call and its shareable link |
| `POST` | `/calls/end` | Authenticated | End a call |
| `GET` | `/calls/` | Authenticated | List all calls |
| `GET` | `/calls/{host_id}` | Authenticated | List calls by host |
| `GET` | `/calls/logs/{user_id}` | Authenticated | Get call logs for a user |
| `GET` | `/calls/link/{link}` | Public | Resolve a call by its shareable link |
| `GET` | `/turn/credentials` | Authenticated | Metered TURN ICE servers for the client (503 if `METERED_API_KEY` is unset, 502 if Metered fails) |

### WebSocket signaling

Connect to `GET /ws/?token=<access_token>`. The token is validated before the connection is upgraded. Messages are JSON events with an event type and payload; the server routes each type to a handler:

| Event (client → server) | Purpose |
| --- | --- |
| `join_room` | Host creates the room; guests enter the waiting room |
| `accept_participant` | Host admits a waiting guest (persisted as a participant) |
| `decline_participant` | Host rejects a waiting guest |
| `leave_room` | Leave the room; host leaving terminates the call for everyone |
| `get_initiator` | Ask which existing participants to create offers to |
| `offer` | Relay an SDP offer to `target_id` |
| `answer` | Relay an SDP answer to `target_id` |
| `ice_candidate` | Relay an ICE candidate to `target_id` |
| `send_chat_message` | Broadcast a chat message to the room |
| `send_emoji` | Broadcast an emoji reaction to the room |
| `media_state` | Update own mute/video/screen-share flags (`is_muted`, `is_video_off`, `is_screen_sharing`) |

Server → client events (payload fields; `participants` is always the full id list in join order and `participant_details` the matching roster of `{id, name, is_host, is_muted, is_video_off, is_screen_sharing}` objects):

| Event (server → client) | Sent to | Payload |
| --- | --- | --- |
| `host_joined_room` | Host | `message`, `call_id`, `host_id`, `participants`, `participant_details`, `max_participants` (8) |
| `waiting_room` | Joining guest | `message`, `call_id` |
| `new_participant_request` | Host | `message`, `call_id`, `client_id`, `client_name` |
| `accepted_into_room` | Accepted guest | `message`, `call_id`, `participant_id`, `host_id`, `participants` (everyone, self included), `participant_details`, `max_participants` |
| `new_participant` | Existing participants | `message`, `call_id`, `new_participant_id`, `participant` (detail), `participants`, `participant_details` |
| `declined_from_room` | Declined guest | `message`, `call_id` |
| `initiator_res` | Requester | `call_id`, `existing_participants` (peers to offer to), `participant_details` |
| `offer` / `answer` / `ice_candidate` | Addressed participant | `call_id`, `target_id`, `sender_id`, `data` |
| `media_state_changed` | All participants, sender included | `call_id`, `participant_id`, `is_muted`, `is_video_off`, `is_screen_sharing`, `participant` (detail) |
| `chat_message_received` | All participants, sender included | `call_id`, `sender_id`, `sender_name`, `message`, `sent_at` |
| `emoji_received` | All participants, sender included | `call_id`, `sender_id`, `sender_name`, `emoji` |
| `participant_left` | Remaining participants | `message`, `call_id`, `participant_id`, `participants` (remaining), `participant_details` (remaining) |
| `call_terminated` | All participants and waiting room | `message`, `call_id`, `host_id` |
| `left_room` | The leaver | `message`, `call_id` |
| `error` | The client that caused it | `message`, `call_id` where relevant |

Sender identity always comes from the authenticated socket, never from payload fields, and chat/emoji/media/signaling all require room membership on both sides where applicable.

## Testing

Unit tests cover the room state machine (roster/details, the 8-person cap, broadcast exclusion and slow-client drops, participant removal, host-leave teardown), the join/accept/reconnect flows, membership and identity checks on signaling/chat/emoji/media state, disconnect and duplicate-login cleanup, the WebSocket origin check, and the TURN credentials endpoint. Room logic is tested with fake clients and stubbed DB seams, so no database is needed:

```bash
go vet ./...
go test -race ./...
```

## Design decisions and tradeoffs

- **Signaling-only server, peer-to-peer mesh media.** The backend never touches audio/video; it relays small JSON messages and lets browsers connect directly, one `RTCPeerConnection` per participant pair, with the newcomer offering to everyone already in the room. That keeps server bandwidth near zero, but each participant uploads their media once per other participant — at 8 people that is 7 uploads each, which is why the room cap is 8. Larger calls would need an SFU instead of mesh.
- **In-memory rooms.** Live rooms, waiting rooms, and connections are maps guarded by mutexes in the WebSocket manager. Simple and fast, but rooms don't survive a restart and can't span multiple server instances without a shared backplane (e.g. Redis pub/sub).
- **Waiting room with host approval.** Guests don't enter the room — or get relayed signaling — until the host accepts them, and acceptance is persisted to `call_participants`. This gives the host control over who joins a link-shared call.
- **Membership-checked relay.** Offer/answer/ICE handlers verify the sender and target are both participants in the room before forwarding, rather than trusting client-supplied IDs blindly.
- **Token-in-query WebSocket auth.** Browsers can't set headers on WebSocket handshakes, so the access token travels as a query parameter and is validated before upgrade. Convenient, but tokens in URLs can end up in logs — worth revisiting (e.g. short-lived one-time tickets).
- **Gin + sqlc + pgx.** Gin for routing/middleware, explicit SQL compiled to typed Go by sqlc, and a bounded `pgx` pool — a conventional, low-magic stack.

## Limitations and roadmap

Honest state of the project as it exists in this repo:

- **Single-instance only.** Rooms and connections live in one process's memory; horizontal scaling needs shared state and cross-instance event routing.
- **8-person mesh cap.** Upload bandwidth per participant grows with every added peer; bigger rooms need an SFU (and the signaling contract here would change with it).
- **TURN is optional and external.** Without `METERED_API_KEY` there is no TURN relay, so calls between restrictive NATs may fail; with it, NAT traversal depends on Metered's availability.
- **Access token in the WebSocket URL** risks leaking via logs/history; a short-lived ticket exchange would be safer.
- **No Docker setup or CI** are included, and there is no migration runner — schema files must be applied manually.
- Natural next steps: a migration command, short-lived WebSocket tickets, and — if larger calls are a goal — evaluating an SFU instead of full mesh.
