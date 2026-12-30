# 接入 Claude Code、Codex 等

所有工具都只要两样东西：**地址**和 **Key**。两样都在门户「我的 Key」这一页，管理员发给你的邀请信息里也有。

<Shot name="portal-keys" alt="我的 Key 页面，地址和 Key 都在这里">

1. **新建 Key**：没有 Key，或者忘了，都点这里建一把。完整的 Key 只显示这一次，当场复制。
2. **已有的 Key**：只显示头尾几位，用来认出是哪一把。
3. **更多操作**：换掉、删掉。
4. **接入地址**：点右边的图标复制。

</Shot>

地址拆开看是这三段：

<Address />

工具不一样，后面那段 `/v1` 有的要加、有的不加。**接不通时先看这里，最常错的就是它。**

| 工具 | 地址填 |
| --- | --- |
| Claude Code | `https://relay.example.com`（后面不加 `/v1`） |
| Codex、OpenAI SDK、大多数客户端 | `https://relay.example.com/v1` |
| Gemini CLI | `https://relay.example.com`（后面不加 `/v1beta`） |

下面例子里的 `https://relay.example.com` 都要换成你的地址。装在自己机器上的，就是 `http://localhost:8317`。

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
# 一直连着，每一轮只发新增的内容
supports_websockets = true
# 可选：让 Codex 列出这把 Key 能用的模型
model_catalog_url = "https://relay.example.com/v1/codex/model-catalog"
```

Key 放在环境变量里：

```bash
export CLIRELAY_API_KEY=sk-你的Key
codex
```

::: tip `supports_websockets = true` 一定要写
不写这一行，Codex 每一轮都把整段对话重新上传一遍，以前贴过的截图也算在内。对话越长、截图越多，等得越久，流量也越大。写上之后每张图只传一次。

已经在用的，加上这一行再重开 Codex 就行，旧对话可以接着聊。连不上 WebSocket 时，Codex 试几次后会自己改回原来的方式。

用别的软件接 Codex 模型时，接口能选的话选 **Responses**，不要选 Chat Completions，后者只能每一轮整段重传。
:::

::: tip 用桌面客户端的，模型清单要存成文件
桌面客户端目前不认 `model_catalog_url`，菜单里会是空的。把清单存到本地，两边就都能选：

```bash
curl -fsSL https://relay.example.com/v1/codex/model-catalog -H "Authorization: Bearer sk-你的Key" -o ~/.codex/relay-models.json
```

然后去掉 `model_catalog_url` 那一行，在配置文件最上面写 `model_catalog_json = "relay-models.json"`。以后能用的模型有变化，重新运行一次。门户的「使用教程」里有带图的完整步骤，命令已经填好你的 Key。
:::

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

门户「可用模型」里列出来的都能用，点一下名字就复制，照原样填：

<Shot name="portal-models" alt="可用模型页面">

1. **可用模型**：点这个标签。
2. **模型名**：点一下就复制。

</Shot>

也可以直接问接口：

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
