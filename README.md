<p align="center">
  <img src="mcpb/icon.png" alt="goelevenlabs icon" width="128">
</p>

<h1 align="center">goelevenlabs</h1>

A single static Go binary (`CGO_ENABLED=0`, ~9 MB, no runtime dependencies) that turns a script into **one finished audio scene**: several voices, a music bed that automatically dips under speech, looping ambience and timed sound effects. The result is loudness-normalised and comes with subtitles and a cue sheet. It runs as an MCP server for Claude Desktop and Claude Code, and also as a CLI.

## Tools

| Tool | What it does |
|---|---|
| `render_scene` | Script → mixed scene. Dialogue (Eleven v4 by default) + `{music:}` + `{ambience:}` + `{sfx:}` cues. Writes `.mp3`/`.wav`, `.srt` subtitles, a `.cues.json` cue sheet and optional stems |
| `generate_dialogue` | Multi-voice dialogue only, as one file with per-line timings |
| `generate_sound_effect` / `generate_music` | A single sound effect (or loop) / a music track, saved as MP3 |
| `mix_audio` | Joins or mixes existing local files: concatenate clips, or lay music under dialogue with ducking. **Costs no credits** |
| `search_voices`, `manage_cast` | Find voices; remember which voice plays which character, and their default voice effects |
| `manage_pronunciation` | Lexicon of names to always pronounce a certain way: `set`, `remove`, `list`, `sync`, and `preview` (speaks a test sentence) |
| `voice_effects_catalog` | Valid effect names: reverb rooms, filters (phone, old_radio…), background noises |
| `design_voice`, `save_designed_voice` | Create a new voice from a description: several previews are saved as MP3s, and the one you keep goes into your voice library and, optionally, straight into the cast |
| `generate_image` | Portraits and scene art (Gemini 3.x / 2.5 image models, Seedream 5), with optional reference images for edits or a consistent look |
| `generate_video` | Short clips with Veo 3.1 Fast (4–8 s, text or first/last frame), Seedance 2.5 (reference images, video or audio) or Creatify Aurora (lip-sync). **Billed:** calls without `confirm: true` only return a summary |
| `talking_portrait` | Renders a line in a character's voice (cast, lexicon and effects apply) and lip-syncs a portrait to it. Speech is rendered first, so you can check it before paying for video |
| `check_generation` | Collects an image or video that was still generating when its tool call returned |
| `voice_changer` | Speech-to-speech: re-voices a local recording as a cast character or any voice, keeping your timing and delivery |
| `isolate_audio` | Removes background noise and music from a recording |
| `transcribe` | Speech-to-text (Scribe) with optional speaker labels; writes a `.md` transcript and `.srt`. Long files need `confirm: true` |
| `align_transcript` | Forced alignment: times known text against audio for an exact `.srt` |
| `remix_voice` | Variations of an existing voice (older, hoarse, possessed…); keep one with `save_designed_voice` |
| `plan_music` | Drafts a sectioned composition plan to edit and pass to `generate_music` as `composition_plan` |
| `separate_stems` | Splits a track into stems (vocals, drums, bass…). **Billed:** needs `confirm: true` |
| `score_video` | Generates music for a local video. **Billed:** needs `confirm: true` |
| `dub` | Dubs a local video or recording (or a URL) into other languages: `start` (one dub per language), `status`, `download` (`.mp4`/`.mp3` plus `.srt` to `dubs/`), `list`, `delete`. **Billed:** `start` needs `confirm: true` |
| `clone_voice` | Instant Voice Clone from 1–25 recordings of one speaker, optionally added straight to the cast. Uses a voice slot and needs `confirm: true`. Only clone voices you have the right to use. Professional Voice Cloning is done on the ElevenLabs website |
| `studio` | Long-form Studio projects: create an audiobook from a document or URL, generate a podcast, convert, download (`.mp3` or a `.zip` of chapters to `studio/`), list, get, delete. Creating, converting and deleting need `confirm: true` |
| `history` | Lists, inspects, downloads (to `history/`) or deletes past generations. Deleting needs `confirm: true` and can't be undone. Costs no credits |
| `account_status`, `list_outputs`, `play_audio` | Credits and cache; recent renders; play a file on the Mac's speakers (`afplay`) |

There is also a prompt, `scene_script_guide`, describing the script syntax.

## Models

Speech uses **Eleven v4** (`eleven_v4`) unless you pick another with `model`. Options: `eleven_v4_turbo` (faster), `eleven_v3`, `eleven_v3_conversational`, `eleven_multilingual_v2` (steady narration) and `eleven_flash_v2_5` (lowest latency). Audio tags such as `[whispers]` and `[laughs]` work with v4, v4 Turbo and v3. Sound effects default to `eleven_text_to_sound_v3`; music takes `music_v1`, `music_v2` or `music_v2_5`; transcription defaults to `scribe_v2`. Changing the model changes the request, so earlier cached renders are not reused.

## Script syntax

```
{ambience: night forest, crickets, crackling campfire | -22dB}
{music: slow fingerpicked folk guitar | -17dB | fade=3}
TRAVELER: [nervous] We came a long way to find you, old one.
SKERRIT: [chuckles warmly] Everyone does, child. Sit.
{sfx: distant wolf howl | -12dB | pan=-0.6 | 3s | at=+0.3}
{pause: 1.2}
{voicefx: SKERRIT | env=hall | send=0.6}
SKERRIT: [whispers] Listen.
TRAVELER: [relieved] Thank you.
{music: stop}
```

- **Cue options:** `-6dB`, `fade=` / `fadein=` / `fadeout=`, `pan=`, `2s`, `influence=`, `vocals`, `duck` / `noduck`, `model=`, and `at=` (`+0.4`, `line:3`, `after:3`, `12.5`).
- **Local files:** `{sfx: file=/path/door.wav}` uses an existing file instead of generating one.
- **Voice effects:** `{voicefx: NAME | env=hall | filter=phone | noise=cafe | distance=0.4 | send=0.6 | pan=-0.3}` applies from that point on; `{voicefx: NAME | none}` turns them off; NAME can be `all`.
- **Speaker names** are looked up in this order: the scene's `voices`, then the saved cast, then a match against your voice library names (e.g. `SKERRIT` finds `TW - Skerrit`).

## Pronunciation

The lexicon (`~/.config/goelevenlabs/lexicon.json`) is applied to every render; pass `no_pronunciation: true` to skip it for one render.

- **Alias rules** (`Szass Tam` → `Sass Tahm`) rewrite the text before it's sent. They work with every model, need no extra API permission, and never touch the subtitles or `[audio tags]`. Matching is whole-word and case-insensitive unless you say otherwise, and the longest term wins.
- **IPA / CMU phoneme rules** sync to one ElevenLabs pronunciation dictionary, "goelevenlabs lexicon". Only changed rules are sent, and the current version is attached to every dialogue request. They need the API key's Pronunciation Dictionaries permission set to Write, and only `eleven_v3`, `eleven_v4`, `eleven_v4_turbo` and `eleven_flash_v2` use them; other models get a warning.
- **`preview`** speaks a sentence in any voice, saves it to `pronunciation_previews/`, and can play it right away.

## Voice effects per character

Effects come from, highest priority first: the line itself, then `{voicefx:}` in the script, then the scene's `character_effects`, then the cast's saved effects, then the scene's `voice_effects`.

The `audio_effects` setting applies to a whole request, so lines with different effects are rendered as separate blocks. With models that don't accept continuity hints (such as eleven_v3), those blocks render in parallel. Each block starts 0.3 s after the previous block's speech ends, measured from voice timestamps rather than the end of the clip, so reverb tails ring naturally under the next line. Effect names are checked against the live catalog before anything is generated.

## Voice design, images and video

- **Voice design** works on every plan. Text-to-Voice v3 previews are cached by description; pass `fresh: true` for new candidates.
- **Image and video generation** go through ElevenLabs' `/v1/flows` API, which **needs a Pro plan or above**. On lower plans the tools say so, and nothing is charged.
- **Generations run in the background:** tools wait (images up to 180 s, video up to 300 s by default) and save the result to `<output>/images`, `<output>/video` or `<output>/portraits`.
- **Reuse:** every result can be passed on as `generation:<id>`, e.g. an image as a video's `start_frame` or as a `talking_portrait` image.
- **References** can be local files (sent inline, up to 25 MB), `generation:<id>` or `asset:<id>`.
- **Downloads** come from signed URLs, and the API key is never sent to the storage host.
- **No double billing:** an identical request reuses the earlier generation (`fresh: true` forces a new one). If a reused generation had failed, it is retried once.

## Performance

These numbers come from a test render: 3 lines, music, ambience and one SFX.

- **First render: 8.5 s total.** Dialogue, sound effects and ambience are generated at the same time; music starts as soon as the scene length is known.
- **Re-render after a level change: 0.94 s, 0 credits.** Every API response is cached by its content (`~/Library/Caches/goelevenlabs`), so changing levels, cue positions or mix settings re-uses audio already generated. Pass `fresh: true` for a new take.
- **Mixing is fast:** a 60 s mix with ducking, loudness measurement and limiting takes about 0.11 s.
- **Long scripts** are split into blocks of 1,900 characters or fewer. When the model accepts continuity hints the blocks are linked so the delivery flows from one to the next; when it rejects them (as `eleven_v3` does), goelevenlabs notices and renders the blocks in parallel instead.
- **Lean context:** the tool list costs about 6k tokens per session. Results come back as compact JSON with no duplicate structured copy. `search_voices` returns name, ID, category and labels (pass `details: true` for descriptions). Scene results return line timings; the full timeline is in `.cues.json`. The full script guide is available as the `scene_script_guide` prompt.
- **API calls** reuse HTTP/2 connections, retry with backoff on 429/5xx (honouring `Retry-After`), and run at most 4 at a time (`max_concurrency`).
- **MP3 encoding** uses ffmpeg/LAME (VBR V2) when it is installed, and otherwise a built-in pure-Go encoder (128k CBR). WAV output is always pure Go.

## Configuration

**API key** — the first one found is used:
1. `$ELEVENLABS_API_KEY`. The Claude Desktop extension sets this from the key you enter in its settings form.
2. `~/.config/goelevenlabs/config.json` (`{"api_key": "...", "output_dir": "~/Audio", "max_concurrency": 4, "encoder": "auto"}`); keep it private with `chmod 600`
3. A plain-text key saved in Claude Desktop's settings for this extension or the ElevenLabs Player extension (Claude Desktop usually stores these encrypted, in which case this step finds nothing)

Tip: create a dedicated ElevenLabs key with a credit limit for this server.

The cast is stored in `~/.config/goelevenlabs/cast.json`. Cached API responses (which can include transcripts) are stored owner-only in the user cache directory. To see credit usage, the API key needs the `user_read` permission.

## Build and install

**Claude Desktop (macOS, Apple Silicon), recommended:** download `goelevenlabs-darwin-arm64.mcpb` from the [latest release](https://github.com/swiftj/goelevenlabs/releases/latest) and open it. Claude Desktop installs it as an extension and shows a settings form for your ElevenLabs API key and output folder. Remove any older `goelevenlabs` entry from `claude_desktop_config.json` first, then quit and reopen Claude Desktop. Claude Code sessions in the desktop app use the extension too.

**Other platforms, or from source:**

```bash
go install github.com/swiftj/goelevenlabs@latest   # or build from a clone:
make build      # bin/goelevenlabs (CGO_ENABLED=0, -trimpath, stripped)
make test
make release    # static binaries for darwin/linux/windows
make mcpb       # dist/goelevenlabs-darwin-arm64.mcpb (Claude Desktop extension)
```

- **Claude Desktop without the extension:** `claude_desktop_config.json` → add `"goelevenlabs": {"command": "/absolute/path/to/goelevenlabs"}` under `mcpServers`
- **Claude Code (terminal):** `claude mcp add --scope user goelevenlabs -- /absolute/path/to/goelevenlabs`
- **CLI:** `goelevenlabs render scene.txt`, `goelevenlabs render -dry scene.json`, `goelevenlabs status`

## Roadmap ideas

1. **Line retakes:** regenerate line N with a new seed, keep a history of takes, and re-mix the rest from cache.
2. **Automatic voice design for new characters:** a cast entry written as a description gets a voice designed (Text to Voice) and saved.
3. **Speech-to-text QA:** transcribe the finished render with Scribe and diff it against the script to catch dropped or garbled lines.
4. **Episode assembly:** join scenes into one episode with chapter markers (ID3 CHAP) and intro/outro stingers.
5. **Live DM soundboard:** crossfade between ambience/music presets during play; send output to a Discord voice channel.
6. **Music that follows the scene:** composition plans whose sections line up with scene beats.
7. **Source import:** render read-aloud boxes straight from Obsidian/LegendKeeper notes.
8. **Budget guard:** a pre-render credit estimate, and a per-render spending cap.
9. **Streamable HTTP transport**, so the server can be used from other machines and claude.ai.

## License

MIT. See [LICENSE](LICENSE).
