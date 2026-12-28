# Connect upstreams

An upstream is whoever serves the models. There are two places to add one:

| You have | Go to | Examples |
| --- | --- | --- |
| a subscription | AI Accounts | Claude Pro / Max, ChatGPT Plus / Pro / Team, Google, SuperGrok, Kimi, Qwen |
| an API key | AI Providers | OpenRouter, Bedrock, Vertex, vendor APIs, anything that speaks the OpenAI API |

## With a subscription

AI Accounts → Add AI account, then choose what you want to do:

- **Sign in with the browser** in a new tab. Some vendors then send you to a page that does not open. That is expected: copy the full address from the address bar and paste it back. The page shows where.
- **Use a device code**: open the vendor's page and type the code.
- **Import credentials**: paste a session key, a refresh token or a JSON auth file you already have, several at once if you like.

![Add an AI account](../../../docs/images/readme-showcase/add-ai-account.png)

::: warning Before importing credentials
They are as good as the account itself: whoever holds them can use it. Only take them from your own accounts, and never let somebody else fetch them for you.
:::

The card then shows the plan, how much of each quota window is used, the success rate and when the subscription ends.

## With an API key

Choose a type under AI Providers and enter the key. OpenAI-compatible services also need a base URL, usually ending in `/v1`.

Custom headers, model lists, model aliases and proxies are in the same form.

## What is supported

| Upstream | How |
| --- | --- |
| Anthropic Claude | sign-in, session key, API key |
| OpenAI Codex | sign-in, refresh token, API key |
| Google Gemini | Gemini CLI sign-in, API key |
| Antigravity | sign-in, refresh token |
| xAI Grok | sign-in, SSO cookie |
| Qwen, Kimi | device code |
| iFlow | sign-in, cookie |
| Vertex AI | service account JSON, API key |
| AWS Bedrock | API key or SigV4 |
| OpenCode Go, ClinePass, Ollama Cloud, Command Code | API key |
| anything that speaks the OpenAI API | API key |

## A fixed way out for an account

Create a proxy under Outbound Proxies and bind it to the account or provider. If the proxy breaks, requests through it fail at once instead of hanging, and it is checked in the background until it works again.

## Check that it works

1. The Model Plaza lists the new models.
2. Channel Groups → Simulate a request: pick a key and a model to see which account would serve it. Nothing is sent and nothing is spent.
3. Send a real request and look at it in Request Logs.
