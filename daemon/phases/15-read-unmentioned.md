# Phase 15: reading unmentioned group messages

Goal: in a group where fiona answers only when tagged (`require_mention`),
she can still read the rest of the conversation, so a tagged question can
build on what the group said before it.

Why (owner, 2026-11-22): the household and family groups talk among
themselves and tag fiona now and then. Under `require_mention` the intake
dropped every untagged message, so fiona saw only the tagged ones. The
`history_backfill` key some instances still set did nothing: it was a Discord
option of the Python fork, gone with Discord (9245ae4c). The owner wants the
messages read as they arrive, not fetched when she is tagged, so the reply does
not wait on a backlog: the rows are in the transcript before the tag, and an
engine with a prefix cache can have them prefilled already.

Read first: `internal/signal/intake.go` (`Accept`), `internal/server/chat.go`
(`handle`, `message`, `deliver`), `internal/server/live.go` (`sendAt`,
`next`), `internal/agent/agent.go` (`SendMediaAt`, `buildStepMessages`).

## Setting

`[platforms.signal] read_unmentioned`, else `SIGNAL_READ_UNMENTIONED`
(`true/1/yes/on`), off by default. It matters only with `require_mention`
and only in groups: a DM, and any group message without `require_mention`,
is a turn as before.

## Behaviour

- The intake keeps an allowed member's group message that does not mention
  the account and marks it `Inbound.Unmentioned`; the allow lists apply as
  for any message. A stranger's message is still dropped.
- An unmentioned message is never a command and never answers a pending
  approval or question: `/new` in one is text. It gets no typing indicator, no
  queued ack and no reply. It goes through the chat's ordered work queue, so
  it keeps its place among the chat's messages.
- Its text is what a turn would have had (`userText`: the sender's name in a
  shared group session, the quote, attachments saved and images attached).
  `Session.ReadAt` stores it as a user row stamped with its own send time
  (invariant 2), with no recall, list note or model note, and sends nothing.
  The first one in a chat makes the chat's session, as a first message does.
- While a turn or a compaction runs, the read is held on the live session and
  stored when that ends, after the turn's reply and ahead of whatever runs
  next. A read that fails to store is logged and dropped; nobody waits on it.
- On the wire a run of user rows, and the turn's new user message after them,
  go out as one user message, a paragraph apart (invariant 3). A turn's own
  user row is always followed by its reply, so no other rows are joined and
  existing transcripts send the same bytes. Earlier requests stay a byte
  prefix of later ones: a read row only extends the last user message.
- Read rows are ordinary user rows to everything else: compaction, recall
  indexing (at the next turn), session search, the terminal UI and viewers.

## Not in 15

Warming the engine's cache as reads arrive (a prefill-only request after the
chat goes quiet), which waits on eklow's prefill-only request and disk prefix
cache. A limit on how much unanswered conversation a session holds: compaction
covers it.

## Tests

- `internal/signal`: `TestReadUnmentioned`, `TestConfigFromEnv`.
- `internal/agent` (`read_test.go`): reads join the next turn with their own
  stamps and keep earlier requests a byte prefix; a read image rides the joined
  message; `ReadAt` fails during a turn.
- `internal/server` (`chat_read_server_test.go`): unmentioned messages are
  read with no request or send and a command in one is text; a read during a
  turn follows its reply with no queued ack; without the setting they are
  dropped as before.
