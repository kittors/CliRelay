# 接入 Claude Code、Codex 等

所有工具都只要两样东西：**地址**和 **Key**。Key 用管理员给你的，或者自己在门户「我的 Key」里建。

下面的 `https://relay.example.com` 换成你的地址。自己机器上装的，就是 `http://localhost:8317`。

| 工具 | 地址填 |
| --- | --- |
| Claude Code | `https://relay.example.com`（后面不加 `/v1`） |
| Codex、OpenAI SDK、大多数客户端 | `https://relay.example.com/v1` |
| Gemini CLI | `https://relay.example.com`（后面不加 `/v1beta`） |

最常见的错误就是 `/v1` 该加没加、不该加却加了，接不通时先看这里。

## Claude Code

```bash
export ANTHROPIC_BASE_URL=https://relay.example.com
export ANTHROPIC_AUTH_TOKEN=sk-你的Key
claude
```

想一直生效，写进 `~/.claude/settings.json`：

```json
{
  "env": {
    "ANTHROPIC_BASE_URL": "https://relay.example.com",
    "ANTHROPIC_AUTH_TOKEN": "sk-你的Key"
  }
}
```

## Codex CLI 与 Desktop

改 `~/.codex/config.toml`：

```toml
model_provider = "clirelay"

[model_providers.clirelay]
name = "CliRelay"
base_url = "https://relay.example.com/v1"
env_key = "CLIRELAY_API_KEY"
wire_api = "responses"
# 可选：让 Codex 列出这把 Key 能用的模型
model_catalog_url = "https://relay.example.com/v1/codex/model-catalog"
```

Key 放在环境变量里：

```bash
export CLIRELAY_API_KEY=sk-你的Key
codex
```

`model_catalog_url` 的细节见 [Codex 模型目录接口](/reference/codex-model-catalog)。

## Gemini CLI

```bash
export GOOGLE_GEMINI_BASE_URL=https://relay.example.com
export GEMINI_API_KEY=sk-你的Key
gemini
```

第一次运行问怎么登录时，选用 API Key。Gemini CLI 要求地址是 HTTPS，只有本机的 `localhost` 可以用 HTTP。

## OpenAI SDK

::: code-group

```python [Python]
from openai import OpenAI

client = OpenAI(
    base_url="https://relay.example.com/v1",
    api_key="sk-你的Key",
)

reply = client.chat.completions.create(
    model="claude-sonnet-5-6",
    messages=[{"role": "user", "content": "你好"}],
)
print(reply.choices[0].message.content)
```

```js [Node.js]
import OpenAI from "openai";

const client = new OpenAI({
  baseURL: "https://relay.example.com/v1",
  apiKey: "sk-你的Key",
});

const reply = await client.chat.completions.create({
  model: "claude-sonnet-5-6",
  messages: [{ role: "user", content: "你好" }],
});
console.log(reply.choices[0].message.content);
```

```bash [cURL]
curl https://relay.example.com/v1/chat/completions \
  -H "Authorization: Bearer sk-你的Key" \
  -H "Content-Type: application/json" \
  -d '{"model": "claude-sonnet-5-6", "messages": [{"role": "user", "content": "你好"}]}'
```

:::

同一个地址能调用不同厂商的模型，协议不一样时网关会转换。

## 模型名填什么

以门户「可用模型」里列出的为准。也可以直接问接口：

```bash
curl https://relay.example.com/v1/models -H "Authorization: Bearer sk-你的Key"
```

## 只走某一个渠道分组

管理员给分组配了路径的话，把路径加在 `/v1` 前面，例如：

```text
https://relay.example.com/coding/v1
```

## 用图片和视频模型

| 做什么 | 接口 |
| --- | --- |
| 生成图片 | `POST /v1/images/generations` |
| 修改图片 | `POST /v1/images/edits` |
| 生成视频 | `POST /v1/videos/generations` |

要管理员接了支持生图、生视频的上游才能用。
