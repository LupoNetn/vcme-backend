# vcme-backend

Go backend for VCME video calls: accounts, call links, and the WebSocket signaling layer (rooms, waiting room, SDP offer/answer, and ICE candidate routing) that lets browsers establish peer-to-peer WebRTC connections.

## Overview

WebRTC moves audio and video directly between browsers, but peers can't find each other on their own — they first need a signaling channel to exchange session descriptions (SDP offers/answers) and network candidates (ICE). That signaling channel, plus everything around it, is what this service provides.

A user signs up, creates a call, and gets a shareable call link. The host opens the call and a room is created in memory; guests who join are placed in a waiting room until the host accepts or declines them. Once accepted, the server relays offers, answers, and ICE candidates between the specific participants they are addressed to, and also carries in-call chat messages and emoji reactions. Call metadata, participants, and call logs are persisted in PostgreSQL; the live rooms themselves exist only in server memory.

This repository is the backend only — the browser client that captures media and speaks WebRTC is a separate frontend.

## Features

Verified in the code in this repository:

- **Accounts** — signup and login with bcrypt-hashed passwords, JWT access/refresh token pairs, and a refresh endpoint (`internal/auth`, `internal/util`).
- **Call links** — authenticated users create calls with a title/description and receive a generated call link; a call can be looked up publicly by its link so guests can resolve it before joining.
- **Call management** — list all calls, list calls by host, end a call, and fetch a user's call logs (`internal/calls`).
- **WebSocket signaling** — a single `/ws/` endpoint authenticated by access token (query parameter), with typed JSON events routed to handlers (`internal/ws`).
- **Rooms with a waiting room** — the host creates the room by joining first; later joiners wait until the host accepts (`accept_participant`) or declines (`decline_participant`) them. Only the host can accept/decline, and accepted participants are recorded in the `call_participants` table.
- **Targeted SDP/ICE relay** — `offer`, `answer`, and `ice_candidate` events are forwarded only to the addressed participant, after checking both sender and target are actually in the room, with the sender's ID attached.
- **Mesh bootstrapping** — a `get_initiator` event returns the list of existing participants a newly accepted peer should create offers to.
- **In-call chat and reactions** — `send_chat_message` broadcasts to the room with the sender's display name resolved from the database; `send_emoji` broadcasts emoji reactions.
- **Lifecycle events** — participants are notified when someone leaves (`participant_left`), and everyone is notified with `call_terminated` when the host leaves. Empty rooms are cleaned up from memory.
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
    S-->>G: accepted_into_room (existing participants)
    S-->>H: new_participant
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
│   ├── ws/               # WebSocket manager, rooms, clients, event handlers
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

Create a `.env` file in the repository root (loaded automatically via `godotenv`), or export the variables in your shell. See [Environment variables](#environment-variables).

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
| `CLIENT_URL` | No (default `http://localhost:5173`) | Allowed CORS origin for the frontend |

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

Server → client events include `host_joined_room`, `waiting_room`, `new_participant_request`, `accepted_into_room`, `declined_from_room`, `new_participant`, `initiator_res`, `offer`, `answer`, `ice_candidate`, `chat_message_received`, `emoji_received`, `participant_left`, `call_terminated`, `left_room`, and `error`.

## Testing

There are currently no automated tests in this repository. The standard Go test command will run once tests are added:

```bash
go test ./...
```

## Design decisions and tradeoffs

- **Signaling-only server, peer-to-peer media.** The backend never touches audio/video; it relays small JSON messages and lets browsers connect directly. That keeps server bandwidth near zero, but a full-mesh topology means each participant uploads to every other participant, which limits practical room size.
- **In-memory rooms.** Live rooms, waiting rooms, and connections are maps guarded by mutexes in the WebSocket manager. Simple and fast, but rooms don't survive a restart and can't span multiple server instances without a shared backplane (e.g. Redis pub/sub).
- **Waiting room with host approval.** Guests don't enter the room — or get relayed signaling — until the host accepts them, and acceptance is persisted to `call_participants`. This gives the host control over who joins a link-shared call.
- **Membership-checked relay.** Offer/answer/ICE handlers verify the sender and target are both participants in the room before forwarding, rather than trusting client-supplied IDs blindly.
- **Token-in-query WebSocket auth.** Browsers can't set headers on WebSocket handshakes, so the access token travels as a query parameter and is validated before upgrade. Convenient, but tokens in URLs can end up in logs — worth revisiting (e.g. short-lived one-time tickets).
- **Gin + sqlc + pgx.** Gin for routing/middleware, explicit SQL compiled to typed Go by sqlc, and a bounded `pgx` pool — a conventional, low-magic stack.

## Limitations and roadmap

Honest state of the project as it exists in this repo:

- **Single-instance only.** Rooms and connections live in one process's memory; horizontal scaling needs shared state and cross-instance event routing.
- **No TURN/STUN configuration in this repo.** NAT traversal depends entirely on the frontend's ICE server configuration; calls between restrictive networks may fail without a TURN server.
- **WebSocket origin check accepts all origins** (`CheckOrigin` returns true), even though REST CORS is restricted to `CLIENT_URL`. This should be tightened to the client origin.
- **Access token in the WebSocket URL** risks leaking via logs/history; a short-lived ticket exchange would be safer.
- **No automated tests, Docker setup, or CI** are included, and there is no migration runner — schema files must be applied manually.
- Natural next steps: origin-restricted WebSocket upgrade, tests for the room/waiting-room state machine, a migration command, and — if larger calls are a goal — evaluating an SFU instead of full mesh.
