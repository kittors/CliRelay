# Upgrades and panel versions

CliRelay has two parts, each with its own version. The **service** is the only one you look after; the panel updates itself.

<Flow name="versions" />

| Part | Repository | How it updates |
| --- | --- | --- |
| **Service** (backend) | [kittors/CliRelay](https://github.com/kittors/CliRelay/releases) | You upgrade it |
| **Admin panel** (frontend) | [kittors/codeProxy](https://github.com/kittors/codeProxy/releases) | By itself; it checks every 3 hours |

The panel knows how to talk to an older service: what the service cannot do yet is not shown. A panel that is newer than the service is normal, but new features need the service upgraded too.

System Info tells you what you are running:

<Shot name="system" alt="The System Info page">

1. **Version** of the service.
2. **UI version** of the panel. It is normal for the two to differ.
3. **Check Docker Update**: see whether there is something new.

</Shot>

## Before you upgrade

1. [Back up](/en/deploy/docker#back-up) the database and the configuration.
2. Read the [release notes](https://github.com/kittors/CliRelay/releases). Anything you have to do by hand is at the top.

## Upgrade

### From the panel

System Info → Check Docker Update. If there is something new, this appears:

<Shot name="update" alt="The New Version Found dialog">

1. **From which version to which.** What changed is listed below.
2. **Update now**: it shows each step. The service restarts and the page reconnects by itself.

</Shot>

### Or on the server

```bash
cd CliRelay
git pull
docker compose pull
docker compose up -d
```

The database schema is upgraded on start. With a large database the first start can take a while; watch the log:

```bash
docker compose logs -f cli-proxy-api
```

## Going back

An older version may not be able to read an upgraded database. To go back, restore the backup from before the upgrade and pin the older image:

```bash
# add to .env, with the version you want
CLI_PROXY_IMAGE=ghcr.io/kittors/clirelay:v0.7.8
```

## It keeps saying there is a new version

If the service is up to date and the panel still says so, the panel itself probably did not update. Check in this order:

1. `remote-management.panel-github-repository` in `config.yaml` should be:

   ```yaml
   remote-management:
     panel-github-repository: "https://github.com/kittors/codeProxy"
   ```

   A configuration brought over from another project may still name the old repository, and the panel keeps coming from there.

2. Can the server reach GitHub? If not, set `proxy-url`.
3. Reload the browser page without its cache.

## Pinning the panel

Set `remote-management.disable-control-panel` to `true`. The service then neither downloads nor serves `/manage`, and you host a `panel-dist.zip` of your choice with nginx or similar.

## Update channel

```yaml
auto-update:
  enabled: true
  channel: main   # stable; use dev for new features early
```

`enabled: false` turns update checks off.
