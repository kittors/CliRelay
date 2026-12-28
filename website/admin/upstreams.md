# 接入上游

上游是真正提供模型的那一方。有两个入口：

| 你有的是 | 去哪里 | 例子 |
| --- | --- | --- |
| 订阅账号 | 「AI 账号」 | Claude Pro / Max、ChatGPT Plus / Pro / Team、Google、SuperGrok、Kimi、通义 |
| API Key | 「AI 供应商」 | OpenRouter、Bedrock、Vertex、各家官方 API、任何兼容 OpenAI 的服务 |

## 用订阅账号

「AI 账号」→「添加 AI 账号」，按你要做的事选：

- **浏览器登录**：在新标签页完成授权。有几家授权后会跳到一个打不开的页面，这是正常的，把地址栏里的完整地址复制回来就行，页面上有图示。
- **设备码登录**：打开对方的网页，输入一串代码。
- **导入凭证**：已经有会话密钥、refresh token 或 JSON 认证文件的，直接粘贴，可以一次贴好几条。

![添加 AI 账号](../../docs/images/readme-showcase/add-ai-account.png)

::: warning 导入凭证之前
这些凭证等同于账号本身，谁拿到谁就能用。只从自己的账号里取，不要让别人代取。
:::

加好之后，卡片上能看到套餐、每个额度窗口用了多少、成功率和订阅到期时间。

## 用 API Key

「AI 供应商」里选类型，填 Key。兼容 OpenAI 的服务还要填 Base URL，一般以 `/v1` 结尾。

需要自定义请求头、限定模型、改模型名、绑定代理的，都在同一个表单里。

## 支持哪些

| 上游 | 怎么接 |
| --- | --- |
| Anthropic Claude | 登录、会话密钥、API Key |
| OpenAI Codex | 登录、refresh token、API Key |
| Google Gemini | Gemini CLI 登录、API Key |
| Antigravity | 登录、refresh token |
| xAI Grok | 登录、SSO Cookie |
| Qwen、Kimi | 设备码 |
| iFlow | 登录、Cookie |
| Vertex AI | 服务账号 JSON、API Key |
| AWS Bedrock | API Key 或 SigV4 |
| OpenCode Go、ClinePass、Ollama Cloud、Command Code | API Key |
| 任何兼容 OpenAI 的服务 | API Key |

## 账号要走固定的出口

「出站代理」里建一条，再绑到账号或者供应商上。代理坏了会自动熔断：走它的请求立刻报错，不会干等，同时后台一直探测，好了自动恢复。

## 接完看看能不能用

1. 「模型广场」里有没有出现新的模型。
2. 「渠道分组」→「模拟请求」：选一把 Key 和一个模型，看会走到哪个账号。不发请求，不花额度。
3. 真发一条，去「请求日志」里看结果。
