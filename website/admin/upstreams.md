# 接入上游

CliRelay 自己不生产模型。Claude、ChatGPT、Gemini 这些真正回答问题的，叫**上游**。先接上一个，网关才有得用。

看你手里有什么，走不同的门：

| 你有的是 | 去哪里 | 例子 |
| --- | --- | --- |
| **订阅账号**，每月付费的那种 | 「AI 账号」 | Claude Pro / Max、ChatGPT Plus / Pro / Team、Google、SuperGrok、Kimi、通义 |
| **API Key**，按用量付费的那种 | 「AI 供应商」 | OpenRouter、Bedrock、Vertex、各家官方 API、任何兼容 OpenAI 的服务 |

## 用订阅账号

<Shot name="accounts" alt="AI 账号页面，每个账号是一张卡片">

1. **从这里进**：左边菜单「上游接入」→「AI 账号」。
2. **添加 AI 账号**：点它。

</Shot>

### 登录一下就接上

<Shot name="account-add" alt="添加 AI 账号的弹窗，正在用浏览器登录 Codex">

1. **选一家**：你有哪家的订阅就选哪家。
2. **去登录**：打开那家的登录页，登录并同意授权。
3. **跳到打不开的页面是正常的**：把地址栏里的整段地址复制下来，一个字都别少。
4. **贴回这里**：自动完成，账号会出现在列表里。

</Shot>

Qwen 和 Kimi 更简单：打开它们的网页，输入页面上给的一串代码。

### 已经有登录凭证的，直接导入

<Shot name="account-import" alt="用 Refresh Token 导入账号">

1. **换成导入**：有的叫 Refresh Token，有的叫会话密钥。
2. **贴进来**：一行一个，可以一次贴好几个。
3. **导入**：贴好才能点。
4. **认证文件**：手里是一个 JSON 文件的，走这里。

</Shot>

::: warning 凭证就是账号本身
谁拿到谁就能用。只从自己的账号里取，不要让别人代取，也不要发到聊天群里。
:::

### 接好以后看什么

<Shot name="account-card" alt="一个 AI 账号的卡片">

1. **套餐**：Pro、Max 还是别的。
2. **订阅还剩几天**：快到期了会变色。
3. **成功率**：突然变低，多半是这个账号出问题了。
4. **还剩多少**：右边写着剩百分之几、多久恢复。
5. **更多操作**：登录失效了，点里面的「重新登录授权」。

</Shot>

## 用 API Key

<Shot name="providers" alt="AI 供应商页面，上面一排是类型">

1. **从这里进**：「上游接入」→「AI 供应商」。
2. **选类型**：先在这一排里找有没有你那家；没有就选最后的「OpenAI 兼容提供商」。
3. **新建**。

</Shot>

以 OpenRouter 为例：

<Shot name="provider-new" alt="添加 OpenAI 兼容供应商的弹窗">

1. **名称**：自己认得出就行。
2. **基础地址**：对方文档里叫 Base URL，一般以 `/v1` 结尾。
3. **API 密钥**：对方给你的那一把。
4. **新建**：其他都可以先不填。

</Shot>

自定义请求头、限定模型、改模型名、绑定代理，也都在这个表单里，用到再填。

## 看看能不能用

<Shot name="model-plaza" alt="模型广场页面">

1. **模型广场**：接好之后，这里会多出新的模型。
2. **模型名**：工具里就填这个。

</Shot>

还可以再确认两步：

1. 「渠道分组」→「模拟请求」：看这个模型会走到哪个账号。不发请求，不花额度，见[渠道分组与调度](/admin/routing#为什么走到了这里)。
2. 真发一条，去「请求日志」里看结果。

## 账号要走固定的出口

有些账号要从固定的地方上网。先在「出站代理」里建一条，再到账号或者供应商里选它。

<Shot name="proxies" alt="出站代理页面">

1. **新建代理**：填地址、端口和账号密码。
2. **出口好不好**：坏了会显示出来。走它的请求会立刻报错，不会干等；后台一直在试，好了自动恢复。

</Shot>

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
