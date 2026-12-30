# Claude Code, Codex and others

Every tool needs two things: an **address** and a **key**. Both are on the My keys page of the portal, and in the invitation your administrator sent you.

<Shot name="portal-keys" alt="The My keys page has both the address and the keys">

1. **New Key**: no key yet, or lost it? Create one here. The full key is shown only once, so copy it right away.
2. **Existing keys** show only their first and last characters, so that you can tell them apart.
3. **More actions**: replace or delete a key.
4. **Address**: the icon on the right copies it.

</Shot>

The address has three parts:

<Address />

Some tools want the `/v1` at the end and some do not. **Check this first when a tool cannot connect; it is the most common mistake.**

| Tool | Address |
| --- | --- |
| Claude Code | `https://relay.example.com` (no `/v1`) |
| Codex, OpenAI SDKs, most clients | `https://relay.example.com/v1` |
| Gemini CLI | `https://relay.example.com` (no `/v1beta`) |

In the examples below, replace `https://relay.example.com` with your address. On your own machine it is `http://localhost:8317`.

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
# Stay connected and send only what each turn adds
supports_websockets = true
# Optional: lets Codex list the models this key may use
model_catalog_url = "https://relay.example.com/v1/codex/model-catalog"
```

The key goes into the environment:

```bash
export CLIRELAY_API_KEY=sk-your-key
codex
```

::: tip Always include `supports_websockets = true`
Without it, Codex uploads the whole conversation again on every turn, including every screenshot you pasted earlier. The longer the conversation, the longer the wait and the larger the traffic. With it, each picture is uploaded once.

Already using Codex? Add the line and restart Codex; existing conversations carry on. If a WebSocket cannot be opened, Codex goes back to the old way by itself after a few tries.

When another app lets you choose the endpoint for a Codex model, choose **Responses** rather than Chat Completions, which can only send the whole conversation every time.
:::

::: tip For the desktop app, save the list of models to a file
The desktop app does not read `model_catalog_url` at the moment and shows an empty menu. Save the list on your computer and both can offer the models:

```bash
curl -fsSL https://relay.example.com/v1/codex/model-catalog -H "Authorization: Bearer sk-your-key" -o ~/.codex/relay-models.json
```

Then remove the `model_catalog_url` line and put `model_catalog_json = "relay-models.json"` at the very top of the file. Run the command again when the models you can use change. Guide in the portal has every step with pictures, and its commands already contain your key.
:::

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

Everything listed under Models in the portal works. Click a name to copy it, and use it exactly as it is:

<Shot name="portal-models" alt="The Models page of the portal">

1. **Models**: open this tab.
2. **The model name**: click to copy it.

</Shot>

Or ask the API:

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
