# Codex 原生模型目录接口

CliRelay 提供与现有推理 API 同源的 Codex 原生模型目录接口，供 Codex CLI / Desktop 的 `model_providers.<id>.model_catalog_url` 直接拉取，无需再依赖静态 `model_catalog_json` 文件。

## 接口路径

- 根路径：`GET /v1/codex/model-catalog`
- 分组路径：`GET /:group/v1/codex/model-catalog`（嵌套分组路径同样支持，例如 `/team/codex/v1/codex/model-catalog`）

该接口沿用与 `/v1/models` 相同的 API Key 鉴权、租户隔离、分组筛选、`allowed-models` / `allowed-channels` / `allowed-channel-groups` 规则，以及面板中的模型启用/停用开关。现有 `/models`、`/v1/models` 和 `/backend-api/codex/models` 的响应格式保持不变。

## Codex 配置示例

在 `~/.codex/config.toml` 中配置 provider 时，指向 CliRelay 对应的 `model_catalog_url` 即可：

```toml
model_provider = "clirelay"

[model_providers.clirelay]
name = "CliRelay"
base_url = "https://relay.example.com/v1"
env_key = "CLIRELAY_API_KEY"
wire_api = "responses"
model_catalog_url = "https://relay.example.com/v1/codex/model-catalog"
```

如果使用分组路径：

```toml
[model_providers.clirelay]
name = "CliRelay"
base_url = "https://relay.example.com/my-group/v1"
env_key = "CLIRELAY_API_KEY"
wire_api = "responses"
model_catalog_url = "https://relay.example.com/my-group/v1/codex/model-catalog"
```

启动或运行 Codex 时，通过环境变量 `CLIRELAY_API_KEY` 提供 API Key。本机实测 Codex CLI `0.179.0` 请求该地址时会携带 `Authorization: Bearer <API Key>` 和 `client_version=<版本号>` 查询参数。

## Fast 档位规则

- 目录直接依据上游 Codex 清单（`additional_speed_tiers` / `service_tiers`）中已有的速度档位数据生成；CliRelay 不硬编码 Fast 模型名单。上游未声明档位的模型返回空数组。
- 仅当当前请求作用域（租户、分组、渠道/模型限制）内存在可路由到该模型且配置了档位透传（`codex_service_tier = "pass"`）的 Codex 账号时，才会在目录中暴露 Fast（`priority`）档位。
- 当路由账号处于默认/`drop`/`priority` 等非 `pass` 策略时，即使上游清单声明了 Fast，也不会在目录中标为可选 Fast。

## 缓存与重新加载

- 响应返回强 `ETag`、`Cache-Control: private, max-age=0, must-revalidate` 以及 `Vary: Authorization, X-Api-Key, X-Goog-Api-Key`，避免不同 API Key 之间串缓存。
- 请求携带匹配的 `If-None-Match`（支持精确值、`W/` 弱前缀、多值列表和 `*`）时返回 `304 Not Modified`。
- 在 CliRelay 上架、下架、停用模型或调整 Codex 账号 `codex_service_tier` 后，响应内容与 `ETag` 会随之更新；Codex 重新加载目录即可看到最新模型列表与档位。

## 与 CC Switch 静态导出的关系

`BuildCcSwitchCodexModelCatalog` 与本接口复用同一个 `BuildCodexModelCatalog` 生成器，保证目录字段结构一致。本版本未更改 CC Switch 静态导出的默认行为（静态导出仍保留原有空速度档位语义）。
