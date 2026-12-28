# Codex model catalog endpoint

CliRelay serves a model catalog in the format Codex reads. Point `model_catalog_url` of a Codex provider at it, and Codex CLI and Desktop list the models your key may use, without a static `model_catalog_json` file.

## Paths

- `GET /v1/codex/model-catalog`
- `GET /<group>/v1/codex/model-catalog` for a channel group with a path; nested paths such as `/team/codex/v1/codex/model-catalog` work too

It follows the same rules as `/v1/models`: the API key, the tenant, the channel group, the allowed models, channels and groups, and whether a model is enabled in the panel. `/models`, `/v1/models` and `/backend-api/codex/models` answer as before.

## Codex configuration

In `~/.codex/config.toml`:

```toml
model_provider = "clirelay"

[model_providers.clirelay]
name = "CliRelay"
base_url = "https://relay.example.com/v1"
env_key = "CLIRELAY_API_KEY"
wire_api = "responses"
model_catalog_url = "https://relay.example.com/v1/codex/model-catalog"
```

With a group path, put it into both addresses:

```toml
base_url = "https://relay.example.com/my-group/v1"
model_catalog_url = "https://relay.example.com/my-group/v1/codex/model-catalog"
```

Codex reads the key from the `CLIRELAY_API_KEY` environment variable. Codex CLI `0.179.0` was tested: it sends `Authorization: Bearer <API key>` and a `client_version` query parameter to this address.

## Fast mode

- Speed tiers come from the upstream Codex list (`additional_speed_tiers`, `service_tiers`). CliRelay has no list of Fast models of its own; a model without tiers gets an empty list.
- Fast (`priority`) is offered only if some Codex account that can serve the model for this request passes the tier through (`codex_service_tier = "pass"`).
- Otherwise the model is not marked as Fast, even if the upstream says it could be.

## Caching

- Replies carry a strong `ETag`, `Cache-Control: private, max-age=0, must-revalidate` and `Vary: Authorization, X-Api-Key, X-Goog-Api-Key`, so keys never see each other's list.
- A matching `If-None-Match` gets `304 Not Modified`.
- Enabling, disabling or removing a model, or changing `codex_service_tier` on an account, changes the reply and its `ETag`. Reload the catalog in Codex to see it.
