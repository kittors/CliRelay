# Docker Compose 与备份

还没装的，先跟着[快速开始](/start/quick-start)装起来。这一页讲装好以后有哪些东西、怎么备份。

## 装好之后有什么

<Flow name="compose" />

| 服务 | 作用 |
| --- | --- |
| `clirelay-init` | 第一次启动时生成 `.env` 和 `config.yaml`，跑完就退出 |
| `cli-proxy-api` | CliRelay 本身，端口 8317 |
| `postgres` | 所有运行数据：账号、Key、请求日志、用量 |
| `redis` | 缓存、锁、限流，丢了可以重建 |
| `clirelay-updater` | 在面板里点更新时，由它换镜像 |

| 目录或文件 | 里面是什么 | 要不要备份 |
| --- | --- | --- |
| `.env` | 数据库密码、管理员初始密码 | **要** |
| `config.yaml` | 配置 | **要** |
| `auths/` | 上游账号的登录凭据 | **要** |
| `postgres-data/` | 数据库 | **要**，用下面的方法，不要直接复制 |
| `data/` | 应用的落盘数据 | 要 |
| `redis-data/`、`logs/` | 缓存和日志 | 不用 |

## 常用命令

```bash
docker compose ps                          # 看状态
docker compose logs -f cli-proxy-api       # 看日志
docker compose restart cli-proxy-api       # 重启
docker compose down                        # 停止，数据还在
docker compose exec cli-proxy-api ./cli-proxy-api -tui   # 终端管理界面
```

## 备份

::: danger 没有备份，坏了就全没了
账号、Key、用量记录都在数据库里。至少每天备份一次，并且存到另一台机器上。
:::

数据库要用 `pg_dump` 导出。直接复制正在运行的 `postgres-data/`，恢复出来可能是坏的。

```bash
docker compose exec -T postgres sh -c \
  '. /clirelay-deploy/.env; pg_dump -U "$CLIRELAY_POSTGRES_USER" -Fc "$CLIRELAY_POSTGRES_DB"' \
  > clirelay-$(date +%F).dump

tar czf clirelay-files-$(date +%F).tar.gz .env config.yaml auths data
```

会得到两个文件：一个是数据库，一个是配置和账号凭据。里面什么都有，存到别的机器上，而且只有你自己能读。

## 恢复

在新机器上放好代码，解开文件包，先只启动数据库：

```bash
tar xzf clirelay-files-2026-12-28.tar.gz
docker compose up -d postgres redis

docker compose exec -T postgres sh -c \
  '. /clirelay-deploy/.env; pg_restore -U "$CLIRELAY_POSTGRES_USER" -d "$CLIRELAY_POSTGRES_DB" --clean --if-exists' \
  < clirelay-2026-12-28.dump

docker compose up -d
```

真正需要之前，先找台机器演练一次。

## 管理员密码

- 初始密码在 `.env` 的 `CLIRELAY_ADMIN_PASSWORD`，只在**数据库还是空的**时候用来创建 `admin`。以后再改这一行，不会改掉已有的密码。
- 要改密码：登录后在右上角的账号菜单里改。
- 忘了：让另一个平台管理员在「后台成员」里重置。所以[至少留两个平台管理员](/start/people)。

## 改配置

不用上服务器改文件，在面板里「系统设置」→「配置面板」就能改，保存后多数马上生效：

<Shot name="config" alt="配置面板页面">

1. **搜索设置**：直接打你要找的，比如「端口」「日志」。
2. **源码编辑**：想看整份 `config.yaml` 就切到这里。
3. **一项一格**：带「需重启」标记的，保存后重启才生效。

</Shot>

路由、代理池、API Key 和额度模板存在数据库里，不在这个文件里：第一次启动时从 `config.yaml` 导入并从文件里移除，之后到各自的页面改。其余配置见[配置项](/reference/config)。

## 时区

「今天」从几点算起，由 `timezone` 决定。中国用户设成：

```yaml
timezone: Asia/Shanghai
```
