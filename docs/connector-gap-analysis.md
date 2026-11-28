# Hosted ElevenLabs connector vs. public API: gap analysis

Goal: decide whether goelevenlabs can replace the hosted ElevenLabs MCP connector
(`https://api.elevenlabs.io/v1/mcp`) so the connector can be uninstalled.

Method: every tool the hosted connector exposed in Claude (2026-11-27, ~230 tools) was matched
against the public OpenAPI spec at `https://api.elevenlabs.io/openapi.json`
(420 paths, 573 operations, fetched 2026-11-27).

Legend: ✅ public endpoint exists · 🟡 doable by composing public calls (usually a `PATCH` on the
agent config) · ❌ no public endpoint found · 🏠 already in goelevenlabs

## Summary

| Area | Connector tools (approx.) | Coverage |
|---|---|---|
| Agents: core CRUD, drafts, versions, deployments, duplicate, link, widget, avatar | ~15 | ✅ |
| Agents: config editors (prompt, voice, turn-taking, ASR, guardrails, language presets, built-in tools, workflow nodes/edges, subagents, string-field edits) | ~35 | 🟡 all via `PATCH /v1/convai/agents/{id}` (workflow lives in the agent config schema) |
| Knowledge base (docs, folders, URL/text/file, crawl, RAG index, search, bulk ops, dependents, size) | ~20 | ✅ |
| Tools, MCP servers, secrets, webhooks, pronunciation dictionaries | ~20 | ✅ (`/convai/tools`, `/convai/mcp-servers`, `/convai/secrets`, `/workspace/webhooks`, `/pronunciation-dictionaries` 🏠) |
| Tests (create, simulation, folders, run, results, invocations, generate-from-conversation) | ~20 | ✅ mostly; `generate_test_from_conversation` is 🟡 (read conversation, then create test) |
| Conversations (list, get, audio, summary, search text/semantic, resolve, update, tags, feedback) | ~12 | ✅ |
| Branches, merge proposals, rebase/merge previews, procedures + drafts | ~25 | ✅ except `get_branches_commit_status` and `get_structured_procedure_schema` ❌ |
| Phone numbers, outbound calls, batch calls, WhatsApp | ~15 | ✅ (Twilio / SIP / Exotel / WhatsApp outbound endpoints) |
| Triage tickets | ~10 | ✅ |
| User memory | 6 | Delete fact/entity, erase, export ✅ · `list_memories` / `get_memory` ❌ (export is the only read) |
| Analytics & reporting: `query_analytics`, `get_overview_dashboard`, `get_insights_report`, `get_latest_bi_report`, `get_topics_summary`, `get_summaries`, `count_conversations` | ~8 | Mostly ❌. Only `/convai/agents/{id}/topics`, `/convai/analytics/live-count`, `/convai/settings/dashboard`, `/workspace/analytics/*` exist. Counts/summaries 🟡 by paging `/convai/conversations`. |
| Alerts (`list_alerts`, `get_alert`), `list_channels`, `list_trigger_connections`, `get_connection_dependents` | ~4 | ❌ |
| Settings, LLM list, LLM usage calc, usage limits, account usage | ~6 | ✅ (`/convai/settings`, `/convai/llm/list`, `/convai/.../llm-usage/calculate`, `/v1/usage/character-stats`, `/v1/user/subscription` 🏠) |
| Creative generation: speech, image, video, transcription, voice design/save, list voices | ~8 | ✅ 🏠 for most (`/v1/flows/image|video|text-to-speech`, `/v1/text-to-voice/*`, `/v2/voices`); transcription via `/v1/speech-to-text` (not yet in goelevenlabs) |
| Creative assets / references (`get_available_assets`, `attach_reference_file`, `upload_flow_reference`, `get_generations`) | ~4 | ✅ (`/v1/assets`, `GET /v1/flows/{kind}`) |
| **Flows canvas** (`create_flow`, `get_flow`, `add_flow_node`, `add_flow_asset_node`, `connect/disconnect/duplicate/delete/update_flow_nodes`, `update_node`, `run_flow_nodes`, `get_flow_run_status`, `show_flow_results`, `generate_in_flow`, `list_flows`, `get_flow_node`, `get_flow_node_types`) | ~16 | ❌ Public API has only single generations and **template runs** (`/v1/flows/templates/*`), not canvas editing |
| **Brand kits** (create, from website, items, update, delete, list) | ~9 | ❌ |
| **Creative sandbox** (`execute_sandbox`, `get_sandbox_run`) | 2 | ❌ |
| Guides (`get_guide`, `get_model_guide`, `get_model_schema`) | 3 | n/a: connector-side documentation, not API features |

## Bottom line

- **About 85% of the connector maps to public endpoints**, including the entire Agents platform
  apart from analytics/alerts/memory listing.
- **Not replicable today:** the Flows canvas, brand kits, the creative sandbox, alerts, and the
  analytics/insights/BI reports. If you need any of those, keep the connector (it can stay
  disabled until needed).
- **If you only want generation + Agents CRUD/KB/tests/conversations, goelevenlabs can fully
  replace the connector.**

## Bonus: public API features the connector does not expose

Worth considering for goelevenlabs regardless:

- `/v1/forced-alignment`: align existing audio to text (better `.srt` for non-ElevenLabs audio)
- `/v1/speech-to-text`: transcription
- `/v1/voice-changer`, `/v1/audio-isolation`: speech-to-speech and noise removal
- `/v1/text-to-voice/{voice_id}/remix`: tweak an existing character voice
- `/v1/music/plan`, `/v1/music/stem-separation`, `/v1/music/video-to-music`
- `/v1/dubbing/*`, `/v1/studio/*`, `/v1/history/*`

## Suggested implementation shape (if proceeding)

1. A generic `elevenlabs_api(method, path, query, body)` tool, read-only by default;
   non-GET requires `confirm:true`; a deny-list for outbound-call / batch-calling / campaign /
   WhatsApp-message paths unless explicitly enabled in config.
2. An `api_reference(search)` tool that looks up operations and request schemas in a cached copy
   of `openapi.json`.
3. Hand-written grouped tools only for what you use often (e.g. `agents`, `knowledge_base`,
   `agent_tests`, `conversations`, `transcribe`), each with an `action` parameter.
