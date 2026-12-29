# Docker Compose and backups

Not installed yet? Start with the [Quick start](/en/start/quick-start). This page is about what you have afterwards and how to back it up.

## What you get

<Flow name="compose" />

| Service | What it does |
| --- | --- |
| `clirelay-init` | Writes `.env` and `config.yaml` on the first start, then exits |
| `cli-proxy-api` | CliRelay itself, on port 8317 |
| `postgres` | All data: accounts, keys, request logs, usage |
| `redis` | Cache, locks and rate limits; can be rebuilt |
| `clirelay-updater` | Changes the image when you press Update in the panel |

| File or directory | Contents | Back up? |
| --- | --- | --- |
| `.env` | Database password, first administrator password | **Yes** |
| `config.yaml` | Configuration | **Yes** |
| `auths/` | Upstream logins | **Yes** |
| `postgres-data/` | The database | **Yes**, as shown below; do not copy the directory |
| `data/` | What the application keeps on disk | Yes |
| `redis-data/`, `logs/` | Cache and logs | No |

## Everyday commands

```bash
docker compose ps                          # status
docker compose logs -f cli-proxy-api       # logs
docker compose restart cli-proxy-api       # restart
docker compose down                        # stop; the data stays
docker compose exec cli-proxy-api ./cli-proxy-api -tui   # terminal interface
```

## Back up

::: danger Without a backup, a broken disk takes everything
Accounts, keys and usage are all in the database. Back it up at least once a day, and keep the copy on another machine.
:::

Export the database with `pg_dump`. A copy of a running `postgres-data/` may turn out to be broken when you need it.

```bash
docker compose exec -T postgres sh -c \
  '. /clirelay-deploy/.env; pg_dump -U "$CLIRELAY_POSTGRES_USER" -Fc "$CLIRELAY_POSTGRES_DB"' \
  > clirelay-$(date +%F).dump

tar czf clirelay-files-$(date +%F).tar.gz .env config.yaml auths data
```

You get two files: the database, and the configuration with the account credentials. They hold everything, so keep them on another machine, readable by you alone.

## Restore

On the new machine, get the code, unpack the files and start only the data stores first:

```bash
tar xzf clirelay-files-2026-12-28.tar.gz
docker compose up -d postgres redis

docker compose exec -T postgres sh -c \
  '. /clirelay-deploy/.env; pg_restore -U "$CLIRELAY_POSTGRES_USER" -d "$CLIRELAY_POSTGRES_DB" --clean --if-exists' \
  < clirelay-2026-12-28.dump

docker compose up -d
```

Try it once on a spare machine before you need it.

## The administrator password

- `CLIRELAY_ADMIN_PASSWORD` in `.env` creates `admin` while the **database is still empty**. Changing the line later does not change the password.
- To change it, sign in and use the account menu at the top right.
- Forgotten? Another platform administrator resets it under Admin Members. That is why you should [keep at least two](/en/start/people).

## Changing the configuration

There is no need to edit files on the server. System Settings → Config changes it in the panel, and most changes apply as soon as you save:

<Shot name="config" alt="The Config page">

1. **Search settings**: type what you are looking for, such as proxy, logs or port.
2. **Source Editor**: switch here to see the whole `config.yaml`.
3. **One field per setting**: those marked Restart apply after a restart.

</Shot>

Routing, proxies, API keys and quota templates are not in this file but in the database. The first start imports them from `config.yaml` and removes them from the file; afterwards, change them on their own pages. For the rest see [Configuration keys](/en/reference/config).

## Time zone

`timezone` decides when a day starts:

```yaml
timezone: Asia/Shanghai
```
