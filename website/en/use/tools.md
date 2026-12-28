# Claude Code, Codex and others

Every tool needs two things: an **address** and a **key**. Use the key you were given, or create one under My keys in the portal.

Replace `https://relay.example.com` with your address. On your own machine it is `http://localhost:8317`.

| Tool | Address |
| --- | --- |
| Claude Code | `https://relay.example.com` (no `/v1`) |
| Codex, OpenAI SDKs, most clients | `https://relay.example.com/v1` |
| Gemini CLI | `https://relay.example.com` (no `/v1beta`) |

A missing or extra `/v1` is the most common mistake. Check it first when a tool cannot connect.

## Claude Code

```bash
export ANTHROPIC_BASE_URL=https://relay.example.com
export ANTHROPIC_AUTH_TOKEN=sk-your-key
claude
```

To keep it, put it into `~/.claude/settings.json`:

```json
{
  "env": {
    "ANTHROPIC_BASE_URL": "https://relay.example.com",
    "ANTHROPIC_AUTH_TOKEN": "sk-your-key"
  }
}
```

## Codex CLI and Desktop

Edit `~/.codex/config.toml`:

```toml
model_provider = "clirelay"

[model_providers.clirelay]
name = "CliRelay"
base_url = "https://relay.example.com/v1"
env_key = "CLIRELAY_API_KEY"
wire_api = "responses"
# Optional: lets Codex list the models this key may use
model_catalog_url = "https://relay.example.com/v1/codex/model-catalog"
```

The key goes into the environment:

```bash
export CLIRELAY_API_KEY=sk-your-key
codex
```

Details of `model_catalog_url` are in [Codex model catalog endpoint](/en/reference/codex-model-catalog).

## Gemini CLI

```bash
export GOOGLE_GEMINI_BASE_URL=https://relay.example.com
export GEMINI_API_KEY=sk-your-key
gemini
```

When it asks how to sign in, choose the API key. Gemini CLI insists on HTTPS; only `localhost` may use HTTP.

## OpenAI SDKs

::: code-group

```python [Python]
from openai import OpenAI

client = OpenAI(
    base_url="https://relay.example.com/v1",
    api_key="sk-your-key",
)

reply = client.chat.completions.create(
    model="claude-sonnet-5-6",
    messages=[{"role": "user", "content": "Hello"}],
)
print(reply.choices[0].message.content)
```

```js [Node.js]
import OpenAI from "openai";

const client = new OpenAI({
  baseURL: "https://relay.example.com/v1",
  apiKey: "sk-your-key",
});

const reply = await client.chat.completions.create({
  model: "claude-sonnet-5-6",
  messages: [{ role: "user", content: "Hello" }],
});
console.log(reply.choices[0].message.content);
```

```bash [cURL]
curl https://relay.example.com/v1/chat/completions \
  -H "Authorization: Bearer sk-your-key" \
  -H "Content-Type: application/json" \
  -d '{"model": "claude-sonnet-5-6", "messages": [{"role": "user", "content": "Hello"}]}'
```

:::

One address serves the models of every vendor. The gateway converts between protocols where they differ.

## Which model names to use

The ones listed under Models in the portal. Or ask the API:

```bash
curl https://relay.example.com/v1/models -H "Authorization: Bearer sk-your-key"
```

## Using one channel group only

If your administrator gave a group a path, put it in front of `/v1`:

```text
https://relay.example.com/coding/v1
```

## Images and video

| To | Call |
| --- | --- |
| create an image | `POST /v1/images/generations` |
| edit an image | `POST /v1/images/edits` |
| create a video | `POST /v1/videos/generations` |

They work once your administrator has connected an upstream that offers them.
