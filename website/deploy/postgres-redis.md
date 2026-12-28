# PostgreSQL 与 Redis

CliRelay 需要 PostgreSQL 15 以上和 Redis 7 以上。用 Docker Compose 安装时这两个都自带，不用另外准备。

## 各放什么

| | 放什么 | 丢了会怎样 |
| --- | --- | --- |
| **PostgreSQL** | 账号、Key、角色、路由、请求日志、用量 | 数据就没了，**必须备份** |
| **Redis** | 缓存、锁、限流计数、队列 | 会自动重建，不用备份 |

程序不会去找旧的数据库文件，启动、健康检查和升级时也不会导入数据。很早以前用 SQLite 的版本，请先升级到最后一个带导入功能的版本再升上来。

## 用自己的数据库

`config.yaml`：

```yaml
postgres:
  dsn: "postgres://用户名:密码@主机:5432/库名?sslmode=require"
  max-open-conns: 16
  max-idle-conns: 4

redis:
  enable: true
  addr: "主机:6379"
  password: ""
  db: 0
```

`max-open-conns` 是**每个实例**的上限。几个实例加起来不要超过数据库的 `max_connections`。

## 数据库断一会儿会怎样

- 请求照常转发。额度检查会沿用最近一次读到的用量，默认最多沿用 120 秒，再久就返回 503。
- 记不进数据库的请求日志先存在本地磁盘，恢复后按顺序补写，重启也不会丢。

相关设置在 `db-resilience`。

## 表结构升级

每次启动自动执行，默认每一步最多等 30 秒。硬盘慢或者库很大时可以放宽：

```yaml
# compose.override.yaml
services:
  cli-proxy-api:
    environment:
      CLIRELAY_MIGRATION_TIMEOUT: "5m"
```

升级中途失败会在日志里写明是哪一步，不要手动改迁移记录，先备份再排查。详见[生产检查清单](/deploy/production-checklist)。

## 从很旧的 Compose 文件升上来

1. 备份 `docker-compose.yml`、`.env` 和数据库。
2. 换成仓库里现在的 `docker-compose.yml`。
3. 先启动依赖和更新器，再启动应用：

   ```bash
   docker compose up -d postgres redis clirelay-updater
   docker compose up -d
   ```

更新器太旧、面板提示不支持时，重建它一次：

```bash
docker compose up -d --force-recreate clirelay-updater
```
