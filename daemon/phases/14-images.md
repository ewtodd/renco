# Phase 14: images (generate_image)

Goal (owner, 2026-11-21): the agent can make a picture when asked, in the
terminal and in a chat, on the image server maitred now routes (Radiance
serving Qwen-Image 2.1 Turbo as `radiance/qwen-image-2.1-turbo`). In a chat
the picture arrives in the chat as an attachment; elsewhere it is a file.
Edits (owner, 2026-11-22): the same tool changes pictures, the user's or
its own, through `/v1/images/edits` in its JSON form (pictures as data URLs),
which maitred routes by model as it does generations; the multipart form it
does not route is never used.

The core is a narrow waist: this is a service-gated tool. An instance without
`[images] model` has no `generate_image`, and nothing else changes.

Read first: `phases/13-reports.md` (`chatState.sendFile`),
`internal/tools/images.go` and `read.go` (attaching an image to a result),
`internal/server/chat.go` (`chatRunner`, `saveAttachment`),
`internal/config/config.go` (`Endpoint`).

## Config

```toml
[images]
model = "radiance/qwen-image-2.1-turbo"
provider = "custom"   # optional: a [custom_providers] name; default [model] provider
```

- `config.ImageEndpoint()` resolves it: the model, the provider's
  `base_url`, and its key (`key_env`, from the process environment, then
  `.env`, as for chat models). No `model`: not configured, no tool. A
  `provider` that is not under `[custom_providers]`, or one without a
  `base_url`, is an error: the daemon logs it and starts without the tool
  (and `soa-d query` / `oneshot` print it).
- Settings are free-form in the Nix modules: nothing new to declare there.
  Under `pruneUnmanagedSettings` the table must be in Nix `settings`, as a
  top-level sibling of `model`.

## The tool

`generate_image {prompt, images?, size?, n?, seed?}`, soa's own shape (no
Claude Code counterpart), named like `relay`, `cronjob` and `session_search`.

- `images`, 1 to 10 entries, makes it an edit of those pictures. An entry is
  a plain name of a picture this session made (looked up in its
  `cache/images/<session id>/` first), or a path resolved against the cwd:
  one of the instance's pictures (under `cache/images`, readable even from a
  confined chat) or a file the session may `Read` (a chat reads its
  attachments in `cache/signal`). A missing file, a directory, one over 50 MB
  or one that is not a picture is refused before any request.
- An edit posts `{"model", "prompt", "images": [{"image_url": "data:..."}],
  "size", "n", "output_format": "png"}` to `<base_url>/images/edits`. PNG,
  JPEG and WebP go as they are; another type becomes PNG; a picture over
  2048 pixels on its long side is scaled down (PNG staying PNG, the rest
  becoming JPEG). With no `size`, an edit's is the last picture's shape at
  about 1024x1024's area, each side a multiple of 32 within 256..2048 (the
  server's `auto` would take the model's native 2048x2048 area, five times
  slower).

- `prompt` is required (empty after trimming is an error). `size` is
  `WIDTHxHEIGHT` in pixels, 256 to 2048 a side, default `1024x1024`
  (Turbo: ~2.6 s; 2048x2048 ~13 s). `n` is 1 to 4, default 1. `seed` is
  an integer. A bad `size` or `n` is refused before any request.
- The request: `POST <base_url>/images/generations`, `Authorization: Bearer
  <key>`, `{"model", "prompt", "size", "n", "output_format": "png"}` and
  `seed` when given; `response_format` is never sent (the server refuses
  `url`, and `b64_json` is its answer anyway). Five minutes at most, sent once:
  a 503 here means another llm-mode is up, which no retry fixes.
- An answer that is not 2xx is the error result `{"error": MESSAGE}`, with
  MESSAGE the server's own words, verbatim: `error.message` (OpenAI's shape,
  maitred's), else `error` as a string, else `detail`, else `the image
  server answered HTTP N: <body, cut to 500 bytes>`. When the image server is
  not loaded, maitred's message names the mode to ask the admin for, and the
  model passes it on.
- Each `data[]` entry's `b64_json` is decoded and saved as PNG (bytes in
  another format are converted; an entry without `b64_json`, or one that is
  not an image, is an error) under
  `<home>/cache/images/<session id>/<YYYYMMDD-HHMMSS>-<i>.png` (0600, the
  directories 0700), next to `cache/signal` and `cache/web_fetch`. An
  existing name is never overwritten. The home is the instance's
  (`$SON_OF_ANTON_HOME`), never a hardcoded path.
- The result: `{"success": true, "model", "images": [{"path", "size",
  "seed"?, "revised_prompt"?}, ...]}` (`size` is the saved picture's
  `WxH`). In a chat each entry has `name` in place of `path` (fiona's file
  tools cannot reach the cache), `sent_to_chat: true`, and a `note` saying
  the picture is already in the chat, so she just says it is there.
- **In a chat** (`tools.Env.SendFile`, set by `chatRunner` beside `Relay`)
  each picture goes to the chat through `chatState.sendFile`, in order with
  the chat's messages (the outbox `relay report` uses), as an attachment
  with no text, before the tool returns: so fiona's word about it comes
  after it. A send that fails is the error result, naming how many went.
  Workers, cron jobs, `-q` / `-z` and the terminal have no `SendFile`: the
  result's paths are the pictures.
- **Looking at it.** When the session's model takes images (`Env.Vision`,
  `Env.Attach`), a copy of each picture rides the result as an image part,
  as `Read` attaches an image: at most 1024 pixels on its long side, JPEG
  (quality 85, over white), since it is replayed on every later request of
  the session; `attached: true` and the note say so. Without vision nothing
  is attached and nothing fails: the picture was made.
- The description: it makes new pictures from a description and cannot edit
  an existing one; in a chat the picture arrives on its own as an
  attachment, so just say it is there; elsewhere the result gives the file.
- Not `Concurrent`: two calls in one message run one after the other, so
  their pictures reach a chat in the calls' order and the image server is
  asked once at a time.

## Registration

`server.ImageTool(cfg, home)` builds it from `server.imageGen`, which `/image`
also uses. Present only when configured:

- after the builtins in the daemon's base registry, so interactive sessions
  (workers too), cron jobs that deliver locally, and `general-purpose`
  subagents have it; and in `soa-d query` / `oneshot`;
- in the chat's registry (`regChat`), after `WebFetch`;
- not in a Signal-bound cron job's (`regSignalCron`): it has no chat to send
  to, and a path in its message would reach no one.

A tool list is fixed when a session starts (invariant 1), so a config change
reaches sessions at the next restart.

## /image in a chat

`/image [WIDTHxHEIGHT] <prompt>` makes one picture with no model in between.
With generate_image, the chat's model decides whether to make the picture
and writes its prompt, so a refusal can be the chat model's own; here the
image server is the only judge of what was typed.

- A control command (`parseCommand`): it never reaches the model, and nothing
  of it enters the chat's session, so the conversation and its cache are
  untouched and the model does not know the picture was made.
- The first word is the size when it is digits `x` digits; the rest, trimmed,
  is the prompt, sent exactly as typed, `n` 1. `tools.ImageGen.Generate`
  (shared with the tool) checks the size, asks once and saves the PNG under
  `cache/images/<the chat's session>/` (`cache/images/` when it has none).
- Pictures sent with the command (a caption `/image ...` on them) are the
  ones to change: each is saved to `cache/signal` like any attachment and
  sent as an edit, in the tool's way. An attachment that is not a picture is
  refused with no request.
- The picture is sent through `chatState.sendFile` with no text. A failure is
  one message, `No picture: ` and the server's own words (or why the size was
  refused); `/image` with no prompt answers how to use it; with `[images]`
  unset it says pictures are not set up.
- It runs on the chat's own `pics` queue, after `/image`s before it: a
  picture takes seconds, and `/stop`, the other commands and messages must
  not wait for one.

## Tests (written first)

- `internal/config`: `ImageEndpoint` unset, set (the provider default, the
  key from `.env`), naming a provider, an unknown provider.
- `internal/tools`: bad `size` / `n` / an empty `prompt` refused with no
  request; the request's body and key; the server's error message verbatim
  (`error.message`, `error`, `detail`, a plain body); a JPEG answer saved as
  PNG; nothing attached without vision; a schema whose every parameter is
  described.
- `internal/server`: no `[images]` (or an unknown provider): no tool in a
  session's or a chat's request; with it, an interactive session's call saves
  PNGs under `cache/images/<session>/`, returns their paths and attaches
  copies at most 1024 pixels a side; in a chat the picture is sent to the
  chat as a PNG attachment before fiona's reply, and the result names it
  without a path; the server's error reaches the model verbatim; a local
  cron job has the tool and a Signal-bound one does not.
- `cmd/soa-d`: `oneshot` with `[images]` offers the tool and saves the
  picture; with an unknown provider it says so on stderr and runs without it.
- `internal/server`, `/image`: the prompt as typed and the leading size go in
  one request with no model request, the picture comes back as an attachment
  and is saved; the server's refusal comes back as `No picture: ` and its
  words; no prompt (or a size alone) answers the usage, an out-of-range size
  is refused before any request, and `[images]` unset says so.
- Edits. `internal/tools`: a file by path goes to `/images/edits` as it is,
  the size the last picture's shape at about 1024x1024's area, or the size
  given; a picture the session made, by its name; one over 2048 a side
  scaled down; a path the session may not read, a file that is not a
  picture, a missing one, an empty entry and more than 10 refused with no
  request, while the instance's own pictures stay changeable from a confined
  session. `internal/server`: `/image` with a picture attached changes it
  (one edit, no model request); with an attachment that is not a picture it
  says so; fiona changes a picture the user sent by its attachment path.
